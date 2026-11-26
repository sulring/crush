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
	Short: "Manage the codebase search index",
	Long: `Manage the local search index behind the agent's codebase_search tool.

Crush keeps the index up to date on its own while it runs; these commands
are for inspecting it, building it ahead of time, and trying searches.`,
}

var indexStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show the index's size and embedding progress",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		svc, err := openIndex(cmd)
		if err != nil {
			return err
		}
		defer svc.Close()
		st, err := svc.Status(cmd.Context())
		if err != nil {
			return err
		}
		printIndexStatus(cmd, st)
		return nil
	},
}

var indexSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Update the index now, embedding everything pending",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		svc, err := openIndex(cmd)
		if err != nil {
			return err
		}
		defer svc.Close()
		return runIndexSync(cmd, func(ctx context.Context, progress func(index.Status)) error {
			return svc.Sync(ctx, 10*time.Second, progress)
		}, svc)
	},
}

var indexRebuildCmd = &cobra.Command{
	Use:   "rebuild",
	Short: "Drop the index and build it again",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		vectorsOnly, _ := cmd.Flags().GetBool("vectors")
		svc, err := openIndex(cmd)
		if err != nil {
			return err
		}
		defer svc.Close()
		return runIndexSync(cmd, func(ctx context.Context, progress func(index.Status)) error {
			return svc.Rebuild(ctx, vectorsOnly, 10*time.Second, progress)
		}, svc)
	},
}

var indexSearchCmd = &cobra.Command{
	Use:   "search <query>",
	Short: "Search the index as the agent would",
	Example: `crush index search "where are overlapping playout slots detected"
crush index search --path client "refresh the auth token"`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path, _ := cmd.Flags().GetString("path")
		limit, _ := cmd.Flags().GetInt("limit")
		asJSON, _ := cmd.Flags().GetBool("json")
		svc, err := openIndex(cmd)
		if err != nil {
			return err
		}
		defer svc.Close()
		res, err := svc.Search(cmd.Context(), index.Query{Text: strings.Join(args, " "), Path: path, Limit: limit})
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(res.Hits)
		}
		if res.Status.Files == 0 {
			fmt.Fprintln(cmd.ErrOrStderr(), "The index is empty; run `crush index sync` or start Crush here first.")
		}
		for i, h := range res.Hits {
			how := "keyword"
			switch {
			case h.Keyword && h.Semantic:
				how = "keyword+semantic"
			case h.Semantic:
				how = "semantic"
			}
			fmt.Fprintf(out, "%2d. %s:%d-%d  [%s]\n", i+1, h.Path, h.StartLine, h.EndLine, how)
			if h.Symbol != "" {
				fmt.Fprintf(out, "    %s\n", h.Symbol)
			}
			for _, r := range h.Refs {
				fmt.Fprintf(out, "    ↔ %s\n", r)
			}
		}
		if res.SemanticErr != "" {
			fmt.Fprintf(cmd.ErrOrStderr(), "Semantic search unavailable: %s\n", res.SemanticErr)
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
		svc, err := openIndex(cmd)
		if err != nil {
			return err
		}
		defer svc.Close()
		res, err := svc.Xref(cmd.Context(), index.XrefQuery{Text: q, Kind: kind, Check: check, Unused: unused, All: list})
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
	indexCmd.AddCommand(indexStatusCmd, indexSyncCmd, indexRebuildCmd, indexSearchCmd, indexXrefCmd)
}

func openIndex(cmd *cobra.Command) (*index.Service, error) {
	store, err := loadLocalConfig(cmd)
	if err != nil {
		return nil, err
	}
	if !store.Config().Options.IndexEnabled() {
		return nil, errors.New("the search index is off (options.index.enabled)")
	}
	opts, err := index.OptionsFromConfig(store)
	if err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %v; using keyword search only\n", err)
		opts.Embedder = nil
	}
	return index.Open(cmd.Context(), opts)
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
		return errors.New("a running Crush is updating this index; it keeps it current, so there is nothing to do")
	}
	st, serr := svc.Status(cmd.Context())
	if serr == nil {
		printIndexStatus(cmd, st)
	}
	return err
}

func printIndexStatus(cmd *cobra.Command, st index.Status) {
	out := cmd.OutOrStdout()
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
