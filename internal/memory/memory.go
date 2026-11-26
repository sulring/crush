// Package memory stores the agent's personal, per-project memories: facts
// about the user and the work that cannot be derived from the code, kept
// across sessions. Memories live outside the repository, one Markdown file
// per memory with YAML frontmatter, next to a MEMORY.md index the store
// regenerates on every change.
package memory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/crush/internal/lock"
	"gopkg.in/yaml.v3"
)

// Type classifies what a memory is about.
type Type string

const (
	// TypeUser records who the user is and how they like to work.
	TypeUser Type = "user"
	// TypeFeedback records a correction or preference about how the agent
	// works.
	TypeFeedback Type = "feedback"
	// TypeProject records decisions, gotchas, and ongoing work.
	TypeProject Type = "project"
	// TypeReference records where to find things outside the repository.
	TypeReference Type = "reference"
)

// Types lists every valid memory type.
var Types = []Type{TypeUser, TypeFeedback, TypeProject, TypeReference}

// Valid reports whether t is a known memory type.
func (t Type) Valid() bool { return slices.Contains(Types, t) }

// Source records who wrote a memory.
type Source string

const (
	// SourceAgent is a memory the agent saved with the memory tool.
	SourceAgent Source = "agent"
	// SourceAuto is a memory saved by automatic extraction.
	SourceAuto Source = "auto"
	// SourceUser is a memory the user wrote or edited.
	SourceUser Source = "user"
)

// Valid reports whether s is a known source.
func (s Source) Valid() bool {
	return s == SourceAgent || s == SourceAuto || s == SourceUser
}

// Limits on what a memory may hold. They keep the index short enough to
// inject into every prompt and each memory small enough to read whole.
const (
	MaxNameLen        = 64
	MaxDescriptionLen = 200
	MaxBodyBytes      = 4 * 1024
)

// Caps on the index injected into the system prompt.
const (
	IndexMaxLines = 200
	IndexMaxBytes = 16 * 1024
)

// IndexFile is the name of the index the store maintains.
const IndexFile = "MEMORY.md"

// lockFile serializes writers across processes sharing a store, such as
// two Crush instances in one project.
const lockFile = ".lock"

// lockTimeout bounds how long a write waits for another process.
const lockTimeout = 5 * time.Second

// Errors returned by the store.
var (
	ErrNotFound = errors.New("memory not found")
	ErrInvalid  = errors.New("invalid memory")
)

// Memory is one stored memory.
type Memory struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Type        Type      `json:"type"`
	Source      Source    `json:"source"`
	Created     time.Time `json:"created"`
	Updated     time.Time `json:"updated"`
	Body        string    `json:"body"`
}

// FileName returns the memory's file name within the store.
func (m Memory) FileName() string { return m.Name + ".md" }

// frontmatter is the YAML header of a memory file.
type frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Type        Type   `yaml:"type"`
	Source      Source `yaml:"source"`
	Created     string `yaml:"created"`
	Updated     string `yaml:"updated"`
}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidateName reports whether name can name a memory: a lowercase kebab
// slug, which also rules out path separators and dot segments.
func ValidateName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: name is required", ErrInvalid)
	case len(name) > MaxNameLen:
		return fmt.Errorf("%w: name is longer than %d characters", ErrInvalid, MaxNameLen)
	case !nameRe.MatchString(name):
		return fmt.Errorf("%w: name %q must be lowercase kebab-case (a-z, 0-9, -)", ErrInvalid, name)
	case strings.EqualFold(name+".md", IndexFile):
		// MEMORY.md and memory.md are one file on case-insensitive
		// filesystems.
		return fmt.Errorf("%w: name %q is reserved", ErrInvalid, name)
	}
	return nil
}

// Validate checks a memory before it is written.
func (m Memory) Validate() error {
	if err := ValidateName(m.Name); err != nil {
		return err
	}
	desc := strings.TrimSpace(m.Description)
	switch {
	case desc == "":
		return fmt.Errorf("%w: description is required", ErrInvalid)
	case strings.ContainsAny(desc, "\r\n"):
		return fmt.Errorf("%w: description must be one line", ErrInvalid)
	case len(desc) > MaxDescriptionLen:
		return fmt.Errorf("%w: description is longer than %d characters", ErrInvalid, MaxDescriptionLen)
	}
	if !m.Type.Valid() {
		return fmt.Errorf("%w: type must be one of user, feedback, project, reference", ErrInvalid)
	}
	if m.Source != "" && !m.Source.Valid() {
		return fmt.Errorf("%w: source must be one of agent, auto, user", ErrInvalid)
	}
	body := strings.TrimSpace(m.Body)
	switch {
	case body == "":
		return fmt.Errorf("%w: body is required", ErrInvalid)
	case len(body) > MaxBodyBytes:
		return fmt.Errorf("%w: body is longer than %d bytes", ErrInvalid, MaxBodyBytes)
	}
	if ContainsSecret(desc) || ContainsSecret(body) {
		return fmt.Errorf("%w: it looks like it contains a secret or credential; memories must never store secrets", ErrInvalid)
	}
	return nil
}

// Store reads and writes the memories of one project.
type Store struct {
	dir string
	mu  sync.Mutex
	now func() time.Time
}

// NewStore returns a store rooted at dir. The directory is created on the
// first write.
func NewStore(dir string) *Store {
	return &Store{dir: dir, now: time.Now}
}

// Dir returns the directory holding the memories.
func (s *Store) Dir() string { return s.dir }

// List returns every memory, most recently updated first. Files that do
// not parse are skipped and logged, so one broken file does not hide the
// rest.
func (s *Store) List() ([]Memory, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading memory directory: %w", err)
	}
	var out []Memory
	for _, e := range entries {
		name, ok := memoryFileName(e)
		if !ok {
			continue
		}
		m, err := s.read(name)
		if err != nil {
			slog.Warn("Skipping unreadable memory", "name", name, "error", err)
			continue
		}
		out = append(out, m)
	}
	sortNewestFirst(out)
	return out, nil
}

// memoryFileName reports the memory name of a directory entry, or false
// when the entry is not a memory file.
func memoryFileName(e os.DirEntry) (string, bool) {
	if !e.Type().IsRegular() {
		return "", false
	}
	name, ok := strings.CutSuffix(e.Name(), ".md")
	if !ok || ValidateName(name) != nil {
		return "", false
	}
	return name, true
}

func sortNewestFirst(ms []Memory) {
	slices.SortStableFunc(ms, func(a, b Memory) int {
		if c := b.Updated.Compare(a.Updated); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// Get returns the named memory.
func (s *Store) Get(name string) (Memory, error) {
	if err := ValidateName(name); err != nil {
		return Memory{}, err
	}
	return s.read(name)
}

func (s *Store) read(name string) (Memory, error) {
	data, err := os.ReadFile(filepath.Join(s.dir, name+".md"))
	if errors.Is(err, os.ErrNotExist) {
		return Memory{}, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return Memory{}, err
	}
	m, err := Parse(data)
	if err != nil {
		return Memory{}, err
	}
	// The file name is authoritative; a hand-edited name field must not
	// make one file shadow another.
	m.Name = name
	return m, nil
}

// Parse reads a memory file: YAML frontmatter between "---" lines, then
// the body.
func Parse(data []byte) (Memory, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return Memory{}, fmt.Errorf("%w: missing frontmatter", ErrInvalid)
	}
	header, body, ok := strings.Cut(rest, "\n---")
	if !ok {
		return Memory{}, fmt.Errorf("%w: unterminated frontmatter", ErrInvalid)
	}
	// The closing fence must be a line of its own.
	if body != "" && body[0] != '\n' {
		return Memory{}, fmt.Errorf("%w: unterminated frontmatter", ErrInvalid)
	}
	var fm frontmatter
	if err := yaml.Unmarshal([]byte(header), &fm); err != nil {
		return Memory{}, fmt.Errorf("%w: frontmatter: %v", ErrInvalid, err)
	}
	m := Memory{
		Name:        fm.Name,
		Description: strings.TrimSpace(fm.Description),
		Type:        fm.Type,
		Source:      fm.Source,
		Body:        strings.TrimSpace(body),
	}
	m.Created, _ = time.Parse(time.RFC3339, fm.Created)
	m.Updated, _ = time.Parse(time.RFC3339, fm.Updated)
	return m, nil
}

// Format renders a memory as its file content.
func Format(m Memory) []byte {
	fm := frontmatter{
		Name:        m.Name,
		Description: strings.TrimSpace(m.Description),
		Type:        m.Type,
		Source:      m.Source,
		Created:     formatTime(m.Created),
		Updated:     formatTime(m.Updated),
	}
	header, err := yaml.Marshal(fm)
	if err != nil {
		// Strings only; marshaling cannot fail.
		panic(err)
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	b.Write(header)
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(m.Body))
	b.WriteString("\n")
	return b.Bytes()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// Write creates or replaces the named memory. An update keeps the
// original creation time. The returned memory is what was stored, and
// created reports whether it is new.
func (s *Store) Write(m Memory) (stored Memory, created bool, err error) {
	m.Description = strings.TrimSpace(m.Description)
	m.Body = strings.TrimSpace(m.Body)
	if m.Source == "" {
		m.Source = SourceAgent
	}
	if err := m.Validate(); err != nil {
		return Memory{}, false, err
	}

	unlock, err := s.lock()
	if err != nil {
		return Memory{}, false, err
	}
	defer unlock()

	now := s.now().UTC().Truncate(time.Second)
	existing, err := s.read(m.Name)
	switch {
	case err == nil:
		m.Created = existing.Created
	case errors.Is(err, ErrNotFound):
		created = true
	default:
		// An unparsable file is replaced; its content is lost either way.
		slog.Warn("Replacing unreadable memory", "name", m.Name, "error", err)
	}
	if m.Created.IsZero() {
		m.Created = now
	}
	m.Updated = now

	if err := writeAtomic(filepath.Join(s.dir, m.FileName()), Format(m)); err != nil {
		return Memory{}, false, err
	}
	if err := s.reindex(); err != nil {
		return Memory{}, false, err
	}
	return m, created, nil
}

// Delete removes the named memory.
func (s *Store) Delete(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()

	err = os.Remove(filepath.Join(s.dir, name+".md"))
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	if err != nil {
		return err
	}
	return s.reindex()
}

// lock takes the in-process and the cross-process write locks.
func (s *Store) lock() (func(), error) {
	s.mu.Lock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("creating memory directory: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lockTimeout)
	defer cancel()
	release, err := lock.File(ctx, filepath.Join(s.dir, lockFile))
	if err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("locking memory directory: %w", err)
	}
	return func() {
		release()
		s.mu.Unlock()
	}, nil
}

// reindex rewrites MEMORY.md from the memory files. Callers hold the lock.
func (s *Store) reindex() error {
	ms, err := s.List()
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, IndexFile), []byte(formatIndex(ms)))
}

// formatIndex renders the index file: one line per memory, by name.
func formatIndex(ms []Memory) string {
	sorted := slices.Clone(ms)
	slices.SortFunc(sorted, func(a, b Memory) int { return strings.Compare(a.Name, b.Name) })
	var b strings.Builder
	for _, m := range sorted {
		b.WriteString(IndexLine(m))
		b.WriteString("\n")
	}
	return b.String()
}

// IndexLine renders a memory's index line.
func IndexLine(m Memory) string {
	return fmt.Sprintf("- [%s](%s) — %s", m.Name, m.FileName(), m.Description)
}

// Index returns the full index, as stored in MEMORY.md.
func (s *Store) Index() (string, error) {
	ms, err := s.List()
	if err != nil {
		return "", err
	}
	return formatIndex(ms), nil
}

// PromptIndex returns the index to inject into the system prompt, capped at
// IndexMaxLines lines and IndexMaxBytes bytes. When it does not fit, the
// most recently updated memories are kept and a note says how many were
// left out. It is empty when there are no memories.
func (s *Store) PromptIndex() (string, error) {
	ms, err := s.List()
	if err != nil {
		return "", err
	}
	return promptIndex(ms), nil
}

func promptIndex(ms []Memory) string {
	full := formatIndex(ms)
	if len(ms) <= IndexMaxLines && len(full) <= IndexMaxBytes {
		return strings.TrimSuffix(full, "\n")
	}
	// ms is newest first.
	const noteReserve = 128
	var kept []Memory
	size := 0
	for _, m := range ms {
		line := len(IndexLine(m)) + 1
		if len(kept) == IndexMaxLines-1 || size+line > IndexMaxBytes-noteReserve {
			break
		}
		kept = append(kept, m)
		size += line
	}
	var b strings.Builder
	for _, m := range kept {
		b.WriteString(IndexLine(m))
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "(%d older memories are not listed; the memory tool can still view them by name.)", len(ms)-len(kept))
	return b.String()
}

// Fingerprint summarizes the store's files cheaply, from names, sizes, and
// modification times, so callers can tell whether memories changed
// without reading them.
func (s *Store) Fingerprint() string {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		if _, ok := memoryFileName(e); !ok {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d;", e.Name(), info.Size(), info.ModTime().UnixNano())
	}
	return b.String()
}

// writeAtomic writes data to path through a temporary file and a rename,
// so readers never see a partial file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) //nolint:errcheck
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}
