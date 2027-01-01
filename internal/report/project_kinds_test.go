package report

import (
	"strings"
	"testing"
)

// TestKindsCells: a pipe stays in its cell, and the note about two sources
// stands under a friction table only.
func TestKindsCells(t *testing.T) {
	row := ProjectKind{Kind: "a|b", Words: "w", Latest: "1", Before: "2", Highest: "3", Weeks: "4"}
	k := ProjectKinds{ProjectHistory: ProjectHistory{Project: "/work/demo", Weeks: []ProjectWeek{{}}}, Latest: "2026-01-10",
		Calls: KindTable{Rows: []ProjectKind{row}, Read: true}, Friction: KindTable{Read: true}, MixedSources: true, Coach: "the command"}
	out := Kinds(k)
	if !strings.Contains(out, "\n"+`| a\|b | w | 1 | 2 | 3 | 4 |`+"\n") {
		t.Errorf("the row:\n%s", out)
	}
	if strings.Contains(out, mixedSourcesNote) || !strings.HasSuffix(out, ": the command\n") {
		t.Errorf("without friction:\n%s", out)
	}
	k.Friction.Rows = []ProjectKind{row}
	if out := Kinds(k); !strings.Contains(out, "|\n\n_"+mixedSourcesNote+"_\n\n_") {
		t.Errorf("no note under the friction:\n%s", out)
	}
}
