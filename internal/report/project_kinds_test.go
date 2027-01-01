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

// TestKindsSection: the line, then each table under its charts. A word is a gap,
// and a table without rows is its sentence. Nothing starts a new section.
func TestKindsSection(t *testing.T) {
	k := ProjectKinds{ProjectHistory: ProjectHistory{Weeks: []ProjectWeek{{Week: "2026-01-10"}, {Week: "2026-01-11 to 2026-01-17", Sessions: NoWeekSaved}, {Week: "2026-01-24"}}},
		Latest: "2026-01-24", Before: "2026-01-10", MixedSources: true, Friction: KindTable{Read: true},
		Calls: KindTable{Read: true, Rows: []ProjectKind{{Kind: "a<b", Words: "w", Latest: "1", Before: "2", Highest: "3", Weeks: "4", Rates: []string{"0.50", NoWeekSaved, "0.00"}}}}}
	out := KindsSection(k)
	rest := out
	for _, s := range []string{"<p>2 saved weeks. The latest is 2026-01-24, the saved week before it 2026-01-10.</p>\n<h3>Avoidable failed calls by kind</h3>\n<div class=\"charts-row\">",
		"kind-title\">a&lt;b: w</div>", "<title>a&lt;b: w, per session</title>", "<title>Jan 10: 0.50</title>", "<title>Jan 24: 0</title>",
		"<table class=\"projects kinds\">", "<td data-label=\"Kind\">a&lt;b</td><td data-label=\"What Claude did\">w</td>",
		"</table>\n<h3>Friction by kind</h3>\n<p>None in the weeks that could be read.</p>\n"} {
		_, after, ok := strings.Cut(rest, s)
		if !ok {
			t.Fatalf("no %q, or not in its place:\n%s", s, out)
		}
		rest = after
	}
	if rest != "" || strings.Contains(out, "<polyline") || strings.Count(out, "<circle") != 2 || strings.Contains(out, "<h2") {
		t.Errorf("the section:\n%s", out)
	}
}
