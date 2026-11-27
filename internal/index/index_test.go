package index

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeEmbedder embeds texts as bags of words hashed into 64 dimensions,
// so texts sharing words are close, and counts the texts it embedded.
type fakeEmbedder struct {
	mu    sync.Mutex
	texts []string
	fail  error
}

func (f *fakeEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return nil, f.fail
	}
	out := make([][]float32, len(texts))
	for i, t := range texts {
		if !strings.HasPrefix(t, "Q:") {
			f.texts = append(f.texts, t)
		}
		v := make([]float32, 64)
		for _, w := range strings.Fields(strings.ToLower(t)) {
			for _, part := range splitIdentifier(w) {
				h := fnv.New32a()
				h.Write([]byte(part))
				v[h.Sum32()%64]++
			}
		}
		out[i] = v
	}
	return out, nil
}

func (f *fakeEmbedder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.texts)
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func newTestService(t *testing.T, root string, emb Embedder) *Service {
	t.Helper()
	opts := Options{Root: root, Dir: filepath.Join(t.TempDir(), "idx")}
	if emb != nil {
		opts.Embedder = emb
		opts.EmbeddingID = "fake"
		opts.QueryPrefix = "Q:"
	}
	s, err := Open(t.Context(), opts)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

const scheduler = `package com.example.playout;

/** Detects slots that overlap in the playout schedule. */
public class ConflictDetector {
    public boolean overlaps(Slot a, Slot b) {
        return a.start() < b.end() && b.start() < a.end();
    }
}
`

const auth = `export class TokenRefresher {
  refreshAccessToken(): Observable<string> {
    return this.http.post('/api/auth/refresh', {});
  }
}
`

func TestSearchKeywordFindsIdentifierParts(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "playout/src/ConflictDetector.java", scheduler)
	writeFile(t, root, "client/src/auth.ts", auth)
	writeFile(t, root, ".env", "API_KEY=supersecret")
	s := newTestService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	res, err := s.Search(t.Context(), Query{Text: "where do we detect conflict between slots"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	require.Equal(t, "playout/src/ConflictDetector.java", res.Hits[0].Path)
	require.True(t, res.Hits[0].Keyword)
	require.False(t, res.Semantic)

	res, err = s.Search(t.Context(), Query{Text: "refresh access token"})
	require.NoError(t, err)
	require.Equal(t, "client/src/auth.ts", res.Hits[0].Path)
	require.Contains(t, res.Hits[0].Snippet, "refreshAccessToken")

	// Path filters, as a directory or a glob.
	res, err = s.Search(t.Context(), Query{Text: "refresh access token", Path: "playout"})
	require.NoError(t, err)
	for _, h := range res.Hits {
		require.True(t, strings.HasPrefix(h.Path, "playout/"))
	}
	res, err = s.Search(t.Context(), Query{Text: "refresh", Path: "**/*.ts"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)

	// Credential files are never indexed.
	res, err = s.Search(t.Context(), Query{Text: "API_KEY supersecret"})
	require.NoError(t, err)
	for _, h := range res.Hits {
		require.NotEqual(t, ".env", h.Path)
	}
}

func TestIncrementalUpdatesEmbedOnlyChangedChunks(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("package x\n\n")
	for i := range 4 {
		fmt.Fprintf(&b, "// F%d does things.\nfunc F%d() int {\n", i, i)
		for j := range 40 {
			fmt.Fprintf(&b, "\tv%d := %d\n", j, j)
		}
		b.WriteString("\treturn 0\n}\n\n")
	}
	src := b.String()
	writeFile(t, root, "x.go", src)
	emb := &fakeEmbedder{}
	s := newTestService(t, root, emb)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	first := emb.count()
	require.GreaterOrEqual(t, first, 4)

	st, err := s.Status(t.Context())
	require.NoError(t, err)
	require.Equal(t, st.Texts, st.Embedded)

	// Change one function: only its chunk is embedded again.
	edited := strings.Replace(src, "func F2() int {\n\tv0 := 0", "func F2() int {\n\tv0 := 42", 1)
	writeFile(t, root, "x.go", edited)
	bump(t, root, "x.go")
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	require.Equal(t, first+1, emb.count())

	// Rescanning unchanged files embeds nothing.
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	require.Equal(t, first+1, emb.count())

	// Reverting reuses the vector kept for the old text.
	writeFile(t, root, "x.go", src)
	bump(t, root, "x.go")
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	require.Equal(t, first+1, emb.count())
}

// bump moves a file's mtime forward, so a rewrite within the
// filesystem's timestamp granularity still looks changed.
func bump(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, rel)
	future := time.Now().Add(time.Duration(time.Now().UnixNano()%1000+1) * time.Second)
	require.NoError(t, os.Chtimes(p, future, future))
}

func TestSemanticSearchAndFusion(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "playout/ConflictDetector.java", scheduler)
	writeFile(t, root, "client/auth.ts", auth)
	writeFile(t, root, "README.md", "# Project\n\nA playout system.\n")
	emb := &fakeEmbedder{}
	s := newTestService(t, root, emb)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	res, err := s.Search(t.Context(), Query{Text: "overlaps slot"})
	require.NoError(t, err)
	require.True(t, res.Semantic)
	require.Equal(t, "playout/ConflictDetector.java", res.Hits[0].Path)
	require.True(t, res.Hits[0].Semantic)
	require.True(t, res.Hits[0].Keyword)
}

func TestSearchRefreshesStaleFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	s := newTestService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	// Changed behind the index's back: no watcher in this test.
	writeFile(t, root, "a.ts", "// header line\n"+strings.ReplaceAll(auth, "refreshAccessToken", "renewAccessToken"))
	bump(t, root, "a.ts")

	res, err := s.Search(t.Context(), Query{Text: "refreshAccessToken"})
	require.NoError(t, err)
	for _, h := range res.Hits {
		require.NotContains(t, h.Snippet, "refreshAccessToken")
	}
	res, err = s.Search(t.Context(), Query{Text: "renewAccessToken"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	require.Contains(t, res.Hits[0].Snippet, "renewAccessToken")
}

func TestDeletedFilesLeaveTheIndex(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	writeFile(t, root, "b.java", scheduler)
	s := newTestService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	require.NoError(t, os.Remove(filepath.Join(root, "a.ts")))
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	st, err := s.Status(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, st.Files)
}

func TestSecondProcessIsReadOnlyAndSeesUpdates(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	dir := filepath.Join(t.TempDir(), "idx")
	emb := &fakeEmbedder{}
	opts := Options{Root: root, Dir: dir, Embedder: emb, EmbeddingID: "fake", QueryPrefix: "Q:"}

	w, err := Open(t.Context(), opts)
	require.NoError(t, err)
	defer w.Close()
	r, err := Open(t.Context(), opts)
	require.NoError(t, err)
	defer r.Close()
	require.True(t, w.isWriter())
	require.False(t, r.isWriter())

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, r.Sync(ctx, 100*time.Millisecond, nil), ErrBusy)

	require.NoError(t, w.Sync(t.Context(), time.Second, nil))
	res, err := r.Search(t.Context(), Query{Text: "refresh access token"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	require.True(t, res.Semantic, "the reader loads the writer's vectors")
}

func TestEmbeddingFailuresBackOffWithoutLosingKeywordSearch(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	emb := &fakeEmbedder{fail: fmt.Errorf("connection refused")}
	s := newTestService(t, root, emb)
	err := s.Sync(t.Context(), time.Second, nil)
	require.ErrorContains(t, err, "connection refused")

	res, err := s.Search(t.Context(), Query{Text: "refresh access token"})
	require.NoError(t, err)
	require.NotEmpty(t, res.Hits)
	require.NotEmpty(t, res.Status.EmbedErr)
}

// firewalledEmbedder refuses texts holding markup with a 403, as a web
// application firewall in front of an embedding server does.
type firewalledEmbedder struct {
	fakeEmbedder
}

func (f *firewalledEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	for _, t := range texts {
		if strings.Contains(t, "<xml>") {
			return nil, &StatusError{Code: http.StatusForbidden, Msg: "<html>403 Forbidden</html>"}
		}
	}
	return f.fakeEmbedder.Embed(ctx, texts)
}

func TestEmbeddingSkipsTextsAFirewallRefuses(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	for i := range 3 {
		writeFile(t, root, fmt.Sprintf("feed%d.groovy", i), fmt.Sprintf("class Feed%d {\n  def body = '<xml>feed %d</xml>'\n}\n", i, i))
	}
	emb := &firewalledEmbedder{}
	s := newTestService(t, root, emb)
	s.opts.BatchSize, s.opts.Concurrency = 1, 1
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	st, err := s.Status(t.Context())
	require.NoError(t, err)
	require.Empty(t, st.EmbedErr)
	res, err := s.Search(t.Context(), Query{Text: "refresh access token"})
	require.NoError(t, err)
	require.True(t, res.Semantic)
}

func TestChangeQueueReindexesNotifiedFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "a.ts", auth)
	s := newTestService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	s.Start(t.Context())

	writeFile(t, root, "b.go", "package b\n\n// Brand new fizzbuzzer.\nfunc Fizzbuzz() {}\n")
	s.NotifyChanged(filepath.Join(root, "b.go"))
	require.Eventually(t, func() bool {
		res, err := s.Search(context.Background(), Query{Text: "fizzbuzzer"})
		return err == nil && len(res.Hits) > 0
	}, 5*time.Second, 50*time.Millisecond)
}

func TestUnsafeRoots(t *testing.T) {
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	_, err = Open(t.Context(), Options{Root: home, Dir: t.TempDir()})
	require.ErrorIs(t, err, ErrUnsafeRoot)
	_, err = Open(t.Context(), Options{Root: "/", Dir: t.TempDir()})
	require.ErrorIs(t, err, ErrUnsafeRoot)
}

func TestOpenAIEmbedder(t *testing.T) {
	t.Parallel()
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/embeddings", r.URL.Path)
		gotAuth = r.Header.Get("Authorization")
		var req embedRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if req.Input[0] == "bad" {
			http.Error(w, "input too long", http.StatusBadRequest)
			return
		}
		// Answer out of order; the client sorts by index.
		resp := embedResponse{}
		for i := len(req.Input) - 1; i >= 0; i-- {
			resp.Data = append(resp.Data, struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			}{i, []float32{float32(i), 1, 2, 3}})
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	e := &OpenAIEmbedder{BaseURL: srv.URL + "/v1/", APIKey: "k", Model: "m"}
	vecs, err := e.Embed(t.Context(), []string{"a", "b"})
	require.NoError(t, err)
	require.Equal(t, "Bearer k", gotAuth)
	require.Equal(t, float32(0), vecs[0][0])
	require.Equal(t, float32(1), vecs[1][0])

	_, err = e.Embed(t.Context(), []string{"bad"})
	require.True(t, rejected(err))
}

func TestPrepareAndQuantize(t *testing.T) {
	t.Parallel()
	v := prepareVector([]float32{3, 4, 100}, 2)
	require.InDelta(t, 0.6, v[0], 1e-6)
	require.InDelta(t, 0.8, v[1], 1e-6)

	set := newVectorSet()
	set.add("a", quantize(prepareVector([]float32{1, 0}, 0)))
	set.add("b", quantize(prepareVector([]float32{1, 1}, 0)))
	set.add("c", quantize(prepareVector([]float32{0, 1}, 0)))
	top := set.search(prepareVector([]float32{1, 0.1}, 0), 2)
	require.Len(t, top, 2)
	require.Equal(t, "a", top[0].hash)
	require.Equal(t, "b", top[1].hash)
}

func TestTokens(t *testing.T) {
	t.Parallel()
	require.Equal(t, []string{"schedule", "conflict", "service"}, splitIdentifier("ScheduleConflictService"))
	require.Equal(t, []string{"http", "client", "2"}, splitIdentifier("HTTPClient2"))
	require.Equal(t, []string{"max", "file", "size"}, splitIdentifier("max_file_size"))
	require.Equal(t, "schedule conflict service", expandIdentifiers("new ScheduleConflictService()"))
	require.Equal(t, `"refresh"* OR "token"* OR "refreshtoken"*`, ftsQuery("how to refresh the token? refreshToken"))
	require.Contains(t, ftsQuery("refreshToken"), `"refresh"*`)
}

func TestIsCredentialFile(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]bool{
		".env": true, ".env.local": true, ".env.example": false, "server.pem": true,
		"id_ed25519": true, "app.yml": false, "secrets.json": true, "Main.java": false,
	} {
		require.Equal(t, want, isCredentialFile(name), name)
	}
}

func TestWatcherPicksUpExternalEdits(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "src/a.ts", auth)
	s, err := Open(t.Context(), Options{Root: root, Dir: filepath.Join(t.TempDir(), "idx"), Watch: true})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	s.Start(t.Context())
	require.Eventually(t, func() bool {
		st, err := s.Status(context.Background())
		return err == nil && st.Files == 1 && !st.Scanning
	}, 5*time.Second, 20*time.Millisecond)

	writeFile(t, root, "src/b.go", "package b\n\n// Quux frobnicates widgets.\nfunc Frobnicate() {}\n")
	require.Eventually(t, func() bool {
		res, err := s.Search(context.Background(), Query{Text: "frobnicate widgets"})
		return err == nil && len(res.Hits) > 0 && res.Hits[0].Path == "src/b.go"
	}, 5*time.Second, 50*time.Millisecond)

	require.NoError(t, os.Remove(filepath.Join(root, "src/b.go")))
	require.Eventually(t, func() bool {
		st, err := s.Status(context.Background())
		return err == nil && st.Files == 1
	}, 5*time.Second, 50*time.Millisecond)
}
