package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/crush/internal/agent/tools"
	"github.com/charmbracelet/crush/internal/index"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
)

var indexCmd = &cobra.Command{
	Use:   "index",
	Short: "Manage the codebase search index and documentation sources",
	Long: `Manage the local search indexes behind the agent's codebase_search,
xref and doc_page tools: the working directory's, and one per documentation
source (options.index.docs).

Crush keeps the indexes up to date on its own while it runs; these commands
are for inspecting them, building them ahead of time, and trying searches.`,
}

var indexStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the indexes' size and embedding progress",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		src, svcs, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		for i, svc := range svcs {
			st, err := svc.Status(cmd.Context())
			if err != nil {
				return err
			}
			if i > 0 {
				fmt.Fprintln(cmd.OutOrStdout())
			}
			printIndexStatus(cmd, st)
		}
		return nil
	},
}

var indexSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Update the indexes now, embedding everything pending",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		src, svcs, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		return syncEach(cmd, svcs, func(ctx context.Context, svc *index.Service, progress func(index.Status)) error {
			return svc.Sync(ctx, 10*time.Second, progress)
		})
	},
}

var indexRebuildCmd = &cobra.Command{
	Use:   "rebuild",
	Short: "Drop the indexes and build them again",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		vectorsOnly, _ := cmd.Flags().GetBool("vectors")
		src, svcs, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		return syncEach(cmd, svcs, func(ctx context.Context, svc *index.Service, progress func(index.Status)) error {
			return svc.Rebuild(ctx, vectorsOnly, 10*time.Second, progress)
		})
	},
}

var indexSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the indexes as the agent would",
	Example: `crush index search "where are overlapping playout slots detected"
crush index search --path client "refresh the auth token"
crush index search --source docs "time zone of the date filter"`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path, _ := cmd.Flags().GetString("path")
		limit, _ := cmd.Flags().GetInt("limit")
		asJSON, _ := cmd.Flags().GetBool("json")
		source, _ := cmd.Flags().GetString("source")
		src, _, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		sections, err := src.Search(cmd.Context(), index.Query{Text: strings.Join(args, " "), Path: path, Limit: limit, Source: source})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(sections)
		}
		for si, sec := range sections {
			if len(sections) > 1 {
				if si > 0 {
					fmt.Fprintln(out)
				}
				fmt.Fprintf(out, "== %s\n", sec.Source)
			}
			if sec.Err != nil {
				fmt.Fprintf(out, "Search failed: %v\n", sec.Err)
				continue
			}
			if sec.Status.Files == 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "The index is empty; run `crush index sync` or start Crush here first.")
			}
			for i, h := range sec.Hits {
				how := "keyword"
				switch {
				case h.Keyword && h.Semantic:
					how = "keyword+semantic"
				case h.Semantic:
					how = "semantic"
				}
				if h.Page != nil {
					fmt.Fprintf(out, "%2d. %s  [%s]\n    %s:%d-%d\n", i+1, h.Page.Label(), how, h.Path, h.StartLine, h.EndLine)
				} else {
					fmt.Fprintf(out, "%2d. %s:%d-%d  [%s]\n", i+1, h.Path, h.StartLine, h.EndLine, how)
				}
				if h.Symbol != "" {
					fmt.Fprintf(out, "    %s\n", h.Symbol)
				}
				for _, r := range h.Refs {
					fmt.Fprintf(out, "    ↔ %s\n", r)
				}
			}
			if sec.SemanticErr != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Semantic search unavailable: %s\n", sec.SemanticErr)
			}
		}
		return nil
	},
}

var indexPageCmd = &cobra.Command{
	Use:   "page <id|title|path>",
	Short: "Show a documentation page as the agent reads it",
	Example: `crush index page 662745396
crush index page "Filters › date"
crush index page wiki:Deployment`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		asJSON, _ := cmd.Flags().GetBool("json")
		src, _, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		res, err := src.Page(cmd.Context(), strings.Join(args, " "))
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(res)
		}
		fmt.Fprintln(out, tools.FormatDocPage(res, 0, 1<<30))
		if res.Page == nil {
			return silentError{errors.New("page not found")}
		}
		return nil
	},
}

var indexXrefCmd = &cobra.Command{
	Use:   "xref [query]",
	Short: "Show connections between services: endpoints and callers, publishers and listeners",
	Example: `crush index xref "GET /api/schedules/{id}"
crush index xref ScheduleUpdated
crush index xref --list --kind amqp
crush index xref --check            # exits 1 when problems are found`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		kind, _ := cmd.Flags().GetString("kind")
		list, _ := cmd.Flags().GetBool("list")
		check, _ := cmd.Flags().GetBool("check")
		unused, _ := cmd.Flags().GetBool("include-unused")
		asJSON, _ := cmd.Flags().GetBool("json")
		q := strings.Join(args, " ")
		if q == "" && !list && !check {
			return errors.New("give a query, --list or --check")
		}
		src, _, err := openIndexes(cmd)
		if err != nil {
			return err
		}
		defer src.Close()
		res, err := src.Xref(cmd.Context(), index.XrefQuery{Text: q, Kind: kind, Check: check, Unused: unused, All: list})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			if err := enc.Encode(res.Flows); err != nil {
				return err
			}
		} else {
			fmt.Fprintln(out, tools.FormatXref(res, 0))
		}
		if check && len(res.Flows) > 0 {
			return errXrefIssues
		}
		return nil
	},
}

// errXrefIssues makes `crush index xref --check` exit non-zero for CI
// without printing an error on top of the report.
var errXrefIssues = silentError{errors.New("problems found")}

// silentError fails a command without printing anything more: the
// command already said what went wrong.
type silentError struct{ error }

func init() {
	indexXrefCmd.Flags().String("kind", "", "Only this kind: http, amqp, kafka, stream or a custom kind")
	indexXrefCmd.Flags().Bool("list", false, "List every connection")
	indexXrefCmd.Flags().Bool("check", false, "List problems: unmatched calls and messages, payload drift")
	indexXrefCmd.Flags().Bool("include-unused", false, "With --check, also list endpoints and queues nothing in the project uses")
	indexXrefCmd.Flags().Bool("json", false, "Print flows as JSON")
	indexRebuildCmd.Flags().Bool("vectors", false, "Recompute only the embeddings")
	indexSearchCmd.Flags().String("path", "", "Directory or glob to search within")
	indexSearchCmd.Flags().Int("limit", 10, "Maximum number of results")
	indexSearchCmd.Flags().Bool("json", false, "Print results as JSON")
	indexPageCmd.Flags().Bool("json", false, "Print the page as JSON")
	for _, c := range []*cobra.Command{indexStatusCmd, indexSyncCmd, indexRebuildCmd, indexSearchCmd} {
		c.Flags().String("source", "", "Only this index: code, docs, or a documentation source's name")
	}
	indexCmd.AddCommand(indexStatusCmd, indexSyncCmd, indexRebuildCmd, indexSearchCmd, indexXrefCmd, indexPageCmd)
}

// openIndexes opens the working directory's index and the documentation
// sources, and returns those the --source flag picks, if the command has
// one.
func openIndexes(cmd *cobra.Command) (*index.Sources, []*index.Service, error) {
	store, err := loadLocalConfig(cmd)
	if err != nil {
		return nil, nil, err
	}
	if !store.Config().Options.IndexEnabled() {
		return nil, nil, errors.New("the search index is off (options.index.enabled)")
	}
	ctx := cmd.Context()
	src := &index.Sources{}
	opts, err := index.OptionsFromConfig(store)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %v; using keyword search only\n", err)
		opts.Embedder = nil
	}
	switch svc, err := index.Open(ctx, opts); {
	case errors.Is(err, index.ErrUnsafeRoot):
		// Documentation sources may still be configured.
	case err != nil:
		return nil, nil, err
	default:
		src.Code = svc
	}
	docOpts, _ := index.DocsOptionsFromConfig(store)
	for _, o := range docOpts {
		if opts.Embedder == nil {
			o.Embedder = nil
		}
		svc, err := index.Open(ctx, o)
		if err != nil {
			src.Close()
			return nil, nil, fmt.Errorf("documentation source %s: %w", o.Name, err)
		}
		src.Docs = append(src.Docs, svc)
	}
	if src.Empty() {
		return nil, nil, index.ErrUnsafeRoot
	}
	source := ""
	if f := cmd.Flags().Lookup("source"); f != nil {
		source = f.Value.String()
	}
	svcs, err := src.Select(source)
	if err != nil {
		src.Close()
		return nil, nil, err
	}
	return src, svcs, nil
}

func syncEach(cmd *cobra.Command, svcs []*index.Service, run func(context.Context, *index.Service, func(index.Status)) error) error {
	var errs []error
	for i, svc := range svcs {
		if i > 0 {
			fmt.Fprintln(cmd.OutOrStdout())
		}
		errs = append(errs, runIndexSync(cmd, func(ctx context.Context, progress func(index.Status)) error {
			return run(ctx, svc, progress)
		}, svc))
	}
	return errors.Join(errs...)
}

func runIndexSync(cmd *cobra.Command, run func(context.Context, func(index.Status)) error, svc *index.Service) error {
	errOut := cmd.ErrOrStderr()
	tty := term.IsTerminal(os.Stderr.Fd())
	progress := func(st index.Status) {
		if !tty || !st.Semantic || st.Texts == 0 {
			return
		}
		fmt.Fprintf(errOut, "\rEmbedded %d of %d chunks", st.Embedded, st.Texts)
	}
	err := run(cmd.Context(), progress)
	if tty {
		fmt.Fprint(errOut, "\r\033[K")
	}
	if errors.Is(err, index.ErrBusy) {
		err = errors.New("a running Crush is updating this index; it keeps it current, so there is nothing to do")
	}
	st, serr := svc.Status(cmd.Context())
	if serr == nil {
		printIndexStatus(cmd, st)
	}
	return err
}

func printIndexStatus(cmd *cobra.Command, st index.Status) {
	out := cmd.OutOrStdout()
	if st.Source != "" && st.Source != "code" {
		fmt.Fprintf(out, "Docs:       %s\n", st.Source)
	}
	fmt.Fprintf(out, "Directory:  %s\n", st.Root)
	fmt.Fprintf(out, "Index:      %s\n", st.DBPath)
	fmt.Fprintf(out, "Files:      %d\n", st.Files)
	fmt.Fprintf(out, "Chunks:     %d\n", st.Chunks)
	switch {
	case !st.Semantic:
		fmt.Fprintln(out, "Embeddings: off (keyword search only)")
	case st.Texts > 0:
		fmt.Fprintf(out, "Embeddings: %d of %d (%d%%)\n", st.Embedded, st.Texts, st.Embedded*100/st.Texts)
	default:
		fmt.Fprintln(out, "Embeddings: none yet")
	}
	if st.TooMany {
		fmt.Fprintf(out, "Warning:    more than %d files; indexing stopped (options.index.max_files)\n", st.MaxFiles)
	}
	if len(st.Facts) > 0 {
		var parts []string
		for _, k := range slices.Sorted(maps.Keys(st.Facts)) {
			parts = append(parts, fmt.Sprintf("%s %d", k, st.Facts[k]))
		}
		fmt.Fprintf(out, "Xref facts: %s\n", strings.Join(parts, ", "))
	}
	if st.EmbedErr != "" {
		fmt.Fprintf(out, "Last error: %s\n", st.EmbedErr)
	}
}
