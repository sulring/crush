package index

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/crush/internal/index/xref"
	"github.com/stretchr/testify/require"
)

// copyProject copies the xref fixture project, with its pom.xml,
// build.gradle and package.json modules, to a temporary directory.
func copyProject(t *testing.T) string {
	t.Helper()
	src := filepath.Join("xref", "testdata", "project")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	require.NoError(t, err)
	return dst
}

func titles(flows []xref.Flow) []string {
	var out []string
	for _, f := range flows {
		out = append(out, f.Title)
	}
	return out
}

func TestXrefAcrossModules(t *testing.T) {
	root := copyProject(t)
	s := newTestService(t, root, nil)
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))

	res, err := s.Xref(t.Context(), XrefQuery{Text: "GET /schedules/{id}"})
	require.NoError(t, err)
	require.Equal(t, []string{"GET /api/v1/schedules/{}"}, titles(res.Flows))
	var modules []string
	for _, m := range res.Flows[0].Members {
		modules = append(modules, m.Module)
		require.NotEmpty(t, m.Symbol, "members are named by their chunk")
	}
	require.ElementsMatch(t, []string{"api", "client"}, modules)

	res, err = s.Xref(t.Context(), XrefQuery{Check: true})
	require.NoError(t, err)
	require.Contains(t, titles(res.Flows), "GET /api/v0/old")
	require.Contains(t, titles(res.Flows), "queue playout.schedule")

	st, err := s.Status(t.Context())
	require.NoError(t, err)
	require.Positive(t, st.Facts[xref.KindHTTP])
	require.Positive(t, st.Facts[xref.KindAMQP])

	// Search results say what a chunk connects to.
	sr, err := s.Search(t.Context(), Query{Text: "ScheduleController get schedule"})
	require.NoError(t, err)
	var refs []string
	for _, h := range sr.Hits {
		refs = append(refs, h.Refs...)
	}
	require.Contains(t, strings.Join(refs, "\n"), "GET /api/v1/schedules/{} (1 server, 1 caller)")

	// Changing a constant in one file moves the routes declared with it
	// in another: the client no longer matches.
	routes := filepath.Join(root, "api/src/main/groovy/app/Routes.groovy")
	b, err := os.ReadFile(routes)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(routes, []byte(strings.Replace(string(b), "'/v1'", "'/v2'", 1)), 0o644))
	bump(t, root, "api/src/main/groovy/app/Routes.groovy")
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	res, err = s.Xref(t.Context(), XrefQuery{Text: "/schedules"})
	require.NoError(t, err)
	require.Contains(t, titles(res.Flows), "GET /api/v2/schedules/{}")
	for _, f := range res.Flows {
		if f.Title == "GET /api/v1/schedules/{}" {
			require.True(t, f.Unmatched)
		}
	}

	// Deleting the listener leaves the queue without consumers.
	require.NoError(t, os.Remove(filepath.Join(root, "playout/src/main/groovy/playout/ScheduleListener.groovy")))
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	res, err = s.Xref(t.Context(), XrefQuery{Text: "playout.schedule"})
	require.NoError(t, err)
	for _, f := range res.Flows {
		for _, m := range f.Members {
			require.NotEqual(t, xref.RoleConsume, m.Role)
		}
	}
}

func TestXrefDisabled(t *testing.T) {
	root := copyProject(t)
	s, err := Open(t.Context(), Options{Root: root, Dir: filepath.Join(t.TempDir(), "idx"), NoXref: true})
	require.NoError(t, err)
	defer s.Close()
	require.NoError(t, s.Sync(t.Context(), time.Second, nil))
	res, err := s.Xref(t.Context(), XrefQuery{Text: "x"})
	require.NoError(t, err)
	require.True(t, res.Disabled)
}
