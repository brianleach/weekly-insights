package report

import (
	"strings"
	"testing"
)

// TestKindByProject: a pipe stays in its cell, the lines that have nothing to
// say are not there, and each count is in its own half.
func TestKindByProject(t *testing.T) {
	k := KindProjects{Kind: "a", Words: "did b", Weeks: 1, Latest: "2026-01-10", Read: true,
		Rows: []KindProject{{"x|y", "1", "2", "3", "4"}}}
	out := KindByProject(k)
	if !strings.HasPrefix(out, "# Where it goes wrong: a\n\nClaude did b. It is an avoidable failed call.\n1 saved week. The latest is 2026-01-10.\n\n| Project |") ||
		!strings.HasSuffix(out, "|\n| x\\|y | 1 | 2 | 3 | 4 |\n\n_"+kindsNote+"_\n") {
		t.Errorf("one row and nothing else:\n%s", out)
	}
	k.Rows, k.None, k.Unread, k.LeftOut, k.Friction, k.MixedSources, k.Next = nil, 1, 2, 2, true, true, "the command"
	out = KindByProject(k)
	for _, want := range []string{" It is friction.\n", "\n2 saved windows of another length are left out.\n\nNone in the weeks that could be read.\n\n" +
		"Not listed: 1 project had none in the weeks that could be read, and 2 projects had no week that could be read for it.\n\n_" + twoSources,
		"_\n\nFor every kind in the first of them: the command\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}
