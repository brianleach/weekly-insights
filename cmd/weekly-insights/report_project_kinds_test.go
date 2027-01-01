package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// deniedCompound is a denied command that is not a simple one, so an avoidable
// call without a saved name. deniedStatus is not avoidable.
var deniedCompound = failure{"Bash", `{"command":"cd web && git status"}`, deniedStatus.text}

const noneSeen = "None in the weeks that could be read."

// kinds are the rows of report --project --kinds for dir, of both tables. A
// table that is a sentence is that sentence.
func (h *projectHome) kinds(dir string) (calls, friction []string) {
	h.t.Helper()
	return kindRows(h.t, h.report("--project", dir, "--kinds"))
}

func kindRows(t *testing.T, out string) (calls, friction []string) {
	t.Helper()
	const head = "| Kind | What Claude did | Latest | Week before | Highest | Weeks with it |\n|---|---|---:|---:|---:|---:|\n"
	rows := func(title string) []string {
		_, part, ok := strings.Cut(out, "\n## "+title+"\n\n")
		if !ok {
			t.Fatalf("no %s:\n%s", title, out)
		}
		part, _, _ = strings.Cut(strings.TrimPrefix(part, head), "\n\n")
		return strings.Split(part, "\n")
	}
	return rows("Avoidable failed calls"), rows("Friction")
}

// putCounts writes a saved week with these counts for each path.
func (h *projectHome) putCounts(label string, counts map[string]snapshot.ProjectCounts) {
	h.t.Helper()
	s := snapshot.Snapshot{Window: snapshot.Window{Label: label, Days: 7}, Projects: map[string]int{}, ByProject: counts}
	for path, c := range counts {
		s.Projects[path] = c.Sessions
	}
	if _, err := snapshot.Save(h.paths(), s); err != nil {
		h.t.Fatal(err)
	}
}

// counted is n sessions, all read and all with facets, with these named calls
// and this friction.
func counted(n int, known, friction map[string]int) snapshot.ProjectCounts {
	c := snapshot.ProjectCounts{Sessions: n, TranscriptsRead: n, Known: known, Friction: friction,
		FacetSource: map[string]int{"canonical": n}}
	for _, k := range known {
		c.Failed, c.Avoidable = c.Failed+k, c.Avoidable+k
	}
	return c
}

const (
	editKind = "harness_rule/edit_before_read"
	pathKind = "shell_error/no_such_file"
)

// TestReportKindsDemo: four weeks are saved, then everything they were counted
// from is deleted. The output is the same, byte for byte.
func TestReportKindsDemo(t *testing.T) {
	h := emptyHome(t)
	labels := []string{"2026-01-10", "2026-01-17", "2026-01-24", "2026-01-31"}
	for i, label := range labels {
		at := in(t, label)
		for n := 0; n < 4; n++ {
			var fails []failure
			if n < i {
				fails = append(fails, editBeforeRead)
			}
			if n < 2-i {
				fails = append(fails, missingPath)
			}
			if i == 2 && n == 0 {
				fails = append(fails, deniedCompound)
			}
			friction := map[string]int{}
			if n == 0 {
				friction["wrong_approach"] = 1 + i
			}
			if i == 1 && n < 2 {
				friction["slow_or_verbose"] = 1
			}
			h.add(h.project, at, friction, fails...)
		}
		h.save(label)
		t.Logf("saved the week that ends on %s", label)
	}

	before := h.report("--project", h.project, "--kinds")
	show := func(out string) {
		t.Logf("$ weekly-insights report --project demo-app --kinds\n%s", strings.ReplaceAll(out, h.home, "$HOME"))
	}
	show(before)
	calls, friction := kindRows(t, before)
	wantRows(t, "the calls", calls,
		"| edit_before_read | edited a file before reading it | 2.25 (9 in 4) | 1.50 (6 in 4) | 2.25 (2026-01-31) | 3 of 4 |",
		"| no_such_file | used a path that does not exist | 0.00 (0 in 4) | 0.00 (0 in 4) | 1.50 (2026-01-10) | 2 of 4 |",
		"| denied_command | ran a compound command that the permission classifier denied | 0.00 (0 in 4) | 0.75 (3 in 4) | 0.75 (2026-01-24) | 1 of 4 |")
	wantRows(t, "the friction", friction,
		"| wrong_approach | went at the task the wrong way | 1.00 (4 in 4) | 0.75 (3 in 4) | 1.00 (2026-01-31) | 4 of 4 |",
		"| slow_or_verbose | was slow or wrote too much | 0.00 (0 in 4) | 0.00 (0 in 4) | 0.50 (2026-01-17) | 1 of 4 |")

	for _, dir := range []string{filepath.Join(h.claude, "projects"), filepath.Join(h.root, "session-meta"),
		filepath.Join(h.root, "weekly-facets"), h.project} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("deleted the transcripts, the metadata, the facets and the project directory")
	saved := tree(t, h.root)
	after := h.report("--project", h.project, "--kinds")
	show(after)
	if after != before {
		t.Fatalf("the output changed:\n%s", after)
	}
	if fmt.Sprint(tree(t, h.root)) != fmt.Sprint(saved) {
		t.Error("the report wrote something")
	}
	t.Log("byte-identical")
}

// TestReportKindsText is every line around the tables. A relative DIR prints
// the same.
func TestReportKindsText(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: counted(5, map[string]int{editKind: 3}, nil)})
	one := h.report("--project", h.project, "--kinds")
	if !strings.Contains(one, "\n1 saved week. The latest is 2026-01-10.\n\n## ") ||
		!strings.Contains(one, "| 0.60 (3 in 5) | - | 0.60 (2026-01-10) | 1 of 1 |") {
		t.Errorf("one saved week:\n%s", one)
	}
	h.putCounts("2026-01-17", map[string]snapshot.ProjectCounts{h.project: counted(4, map[string]int{editKind: 6}, nil)})
	h.put("2026-01-17", 30, map[string]int{h.project: 12})
	text := h.report("--project", h.project, "--kinds")
	want := "# What goes wrong: " + h.project + `

2 saved weeks. The latest is 2026-01-17, the saved week before it 2026-01-10.
1 saved window of another length is left out.

## Avoidable failed calls

| Kind | What Claude did | Latest | Week before | Highest | Weeks with it |
|---|---|---:|---:|---:|---:|
| edit_before_read | edited a file before reading it | 1.50 (6 in 4) | 0.60 (3 in 5) | 1.50 (2026-01-17) | 2 of 2 |

## Friction

None in the weeks that could be read.

_1.50 (6 in 4) is 6 in 4 sessions, 1.50 per session. Calls are counted in the sessions whose transcript was read, friction in those with facets, and a rate needs 3 of them. Weeks that overlap share sessions, so nothing is added up over weeks._

For proposed fixes, from the sessions still on disk: weekly-insights coach --project '` + h.project + "'\n"
	if text != want {
		t.Errorf("report --kinds:\n%s\nwant:\n%s", text, want)
	}
	t.Chdir(h.work(""))
	if rel := h.report("--project", "demo-app", "--kinds"); rel != text {
		t.Errorf("a relative DIR prints:\n%s", rel)
	}
}

// TestReportKindsGapWords: each week that is not known has its word, as the
// latest and as the week before, and a week that was read has a 0.
func TestReportKindsGapWords(t *testing.T) {
	bad := func(n int) snapshot.ProjectCounts {
		return counted(n, map[string]int{editKind: n}, map[string]int{"wrong_approach": n})
	}
	unread := bad(4)
	unread.TranscriptsRead, unread.Failed, unread.Avoidable, unread.Known = 0, 0, 0, nil
	bare := bad(4)
	bare.FacetSource, bare.Friction = nil, nil
	damaged := bad(4)
	damaged.Friction = map[string]int{"wrong_approach": -1}
	damaged.Known, damaged.Avoidable = map[string]int{editKind: -4}, -4
	for _, c := range []struct {
		name            string
		week            *snapshot.ProjectCounts // nil: no session
		notSaved        bool
		calls, friction string
		callWeeks       string // Weeks with it
		frictionWeeks   string
	}{
		{"no sessions", nil, false, "no sessions", "no sessions", "1 of 1", "1 of 1"},
		{"not saved", &unread, true, "not saved", "not saved", "1 of 1", "1 of 1"},
		{"no sessions in a week of an older version", nil, true, "no sessions", "no sessions", "1 of 1", "1 of 1"},
		{"no transcript read", &unread, false, "not known", "1.00 (4 in 4)", "1 of 1", "2 of 2"},
		{"no facets", &bare, false, "1.00 (4 in 4)", "no facets", "2 of 2", "1 of 1"},
		{"read, with none", &snapshot.ProjectCounts{Sessions: 4, TranscriptsRead: 4, FacetSource: map[string]int{"canonical": 4}}, false,
			"0.00 (0 in 4)", "0.00 (0 in 4)", "1 of 2", "1 of 2"},
		{"too few", func() *snapshot.ProjectCounts { c := bad(2); return &c }(), false, "- (2 in 2)", "- (2 in 2)", "2 of 2", "2 of 2"},
		{"less than none", &damaged, false, "not known", "not known", "1 of 1", "1 of 1"},
	} {
		for _, latest := range []bool{true, false} {
			h := emptyHome(t)
			label, other := "2026-01-10", "2026-01-17"
			if latest {
				label, other = other, label
			}
			week := map[string]snapshot.ProjectCounts{h.work("notes"): bad(3)}
			if c.week != nil {
				week[h.project] = *c.week
			}
			h.putCounts(other, map[string]snapshot.ProjectCounts{h.project: bad(5)})
			h.putCounts(label, week)
			if c.notSaved {
				h.without(label, "by_project")
			}
			calls, friction := h.kinds(h.project)
			for _, got := range []struct{ row, cell, weeks string }{{calls[0], c.calls, c.callWeeks}, {friction[0], c.friction, c.frictionWeeks}} {
				cells := got.cell + " | 1.00 (5 in 5)"
				if !latest {
					cells = "1.00 (5 in 5) | " + got.cell
				}
				highest := other
				if strings.HasPrefix(got.cell, "1.00") {
					highest = "2026-01-17" // the newest of two equal weeks
				}
				if want := " | " + cells + " | 1.00 (" + highest + ") | " + got.weeks + " |"; !strings.HasSuffix(got.row, want) {
					t.Errorf("%s, latest %v: %s\nwant it to end in%s", c.name, latest, got.row, want)
				}
			}
		}
	}
}

// TestReportKindsUnsavedStretch: the saved week before the latest is not the
// week before when weeks between them were not saved.
func TestReportKindsUnsavedStretch(t *testing.T) {
	h := emptyHome(t)
	for _, label := range []string{"2026-01-10", "2026-01-31"} {
		h.putCounts(label, map[string]snapshot.ProjectCounts{h.project: counted(4, map[string]int{editKind: 2}, map[string]int{"other": 2})})
	}
	out := h.report("--project", h.project, "--kinds")
	calls, friction := kindRows(t, out)
	const cells = " | 0.50 (2 in 4) | no week saved | 0.50 (2026-01-31) | 2 of 2 |"
	wantRows(t, "the calls", calls, "| edit_before_read | edited a file before reading it"+cells)
	wantRows(t, "the friction", friction, "| other | ran into something that no other label fits"+cells)
	if !strings.Contains(out, "\n2 saved weeks. The latest is 2026-01-31, the saved week before it 2026-01-10.\n") {
		t.Errorf("the weeks are named wrong:\n%s", out)
	}
}

// TestReportKindsTooFew: a week with fewer than 3 sessions has no rate and is
// no highest, and 3 are enough.
func TestReportKindsTooFew(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: counted(2, map[string]int{editKind: 9}, map[string]int{"other": 2})})
	calls, friction := h.kinds(h.project)
	wantRows(t, "the calls", calls, "| edit_before_read | edited a file before reading it | - (9 in 2) | - | - | 1 of 1 |")
	wantRows(t, "the friction", friction, "| other | ran into something that no other label fits | - (2 in 2) | - | - | 1 of 1 |")
	h.putCounts("2026-01-17", map[string]snapshot.ProjectCounts{h.project: counted(3, map[string]int{editKind: 1}, nil)})
	calls, _ = h.kinds(h.project)
	wantRows(t, "the calls", calls, "| edit_before_read | edited a file before reading it | 0.33 (1 in 3) | - (9 in 2) | 0.33 (2026-01-17) | 2 of 2 |")
}

// TestReportKindsNothing: the sentence of a table says whether any week could
// be read.
func TestReportKindsNothing(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: {Sessions: 3}})
	calls, friction := h.kinds(h.project)
	wantRows(t, "the calls", calls, "No week could be read.")
	wantRows(t, "the friction", friction, "No week could be read.")
	h.putCounts("2026-01-17", map[string]snapshot.ProjectCounts{h.project: counted(3, nil, nil)})
	calls, friction = h.kinds(h.project)
	wantRows(t, "the calls", calls, noneSeen)
	wantRows(t, "the friction", friction, noneSeen)
}

var latestCount = regexp.MustCompile(` \((\d+) in \d+\) \|`)

// TestReportKindsAddUp: in every week the kinds add up to the avoidable calls
// of the history. What no name stands for is the denied command, and where a
// damaged file has more names than calls that is not known.
func TestReportKindsAddUp(t *testing.T) {
	h := emptyHome(t)
	for i, label := range []string{"2026-01-10", "2026-01-17", "2026-01-24"} {
		at := in(t, label)
		h.add(h.project, at, nil, editBeforeRead, missingPath, failedRun, deniedStatus)
		for range i + 1 {
			h.add(filepath.Join(h.project, "web"), at, nil, deniedCompound, missingPath)
		}
		h.add(h.project, at, nil)
		h.save(label)
		calls, _ := h.kinds(h.project)
		sum := 0
		for _, row := range calls {
			m := latestCount.FindStringSubmatch(row)
			if m == nil {
				t.Fatalf("no count in %s", row)
			}
			n, _ := strconv.Atoi(m[1])
			sum += n
		}
		history := weekRows(t, h.report("--project", h.project))
		if want := strings.Split(history[i], " | ")[4]; strconv.Itoa(sum) != want || len(calls) != 3 {
			t.Errorf("%s: the kinds add up to %d, the week has %s:\n%s", label, sum, want, strings.Join(calls, "\n"))
		}
	}
	h.editCounts("2026-01-24", h.project, func(c *snapshot.ProjectCounts) { c.Avoidable = 0; c.Known[pathKind] = 20 })
	calls, _ := h.kinds(h.project)
	if want := "denied | not known | 1.50 (6 in 4) | 1.50 (2026-01-17) | 2 of 2 |"; !strings.Contains(strings.Join(calls, "\n"), want) {
		t.Errorf("more names than calls:\n%s\nwant %s", strings.Join(calls, "\n"), want)
	}
}

// TestReportKindsPaths: a subdirectory counts toward DIR, a sibling whose name
// starts the same does not, and DIR as a symlink counts each path once.
func TestReportKindsPaths(t *testing.T) {
	h := emptyHome(t)
	one := func() snapshot.ProjectCounts {
		return counted(2, map[string]int{editKind: 2}, map[string]int{"other": 1})
	}
	link := h.work("link-app")
	if err := os.Symlink(h.project, link); err != nil {
		t.Fatal(err)
	}
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: one(), filepath.Join(h.project, "api"): one(),
		h.project + "-old": one(), link: one()})
	for dir, want := range map[string]string{h.project: "1.00 (4 in 4)", link: "1.00 (6 in 6)", h.project + "-old": "- (2 in 2)"} {
		if dir == link {
			// The temporary directory may itself be behind a symlink, and then
			// the recorded path is not the one the link resolves to.
			if resolved, _ := filepath.EvalSymlinks(h.project); resolved != h.project {
				continue
			}
		}
		if calls, _ := h.kinds(dir); !strings.Contains(calls[0], "| "+want+" |") {
			t.Errorf("%s: %s, want %s", dir, calls[0], want)
		}
	}
}

// TestReportKindsUnknownName: a name of another version is printed as the file
// has it, on one line and in one cell, and is no kind this version knows.
func TestReportKindsUnknownName(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: counted(4,
		map[string]int{"harness_rule/a|b\x1b[2J": 8, "harness_rule/no_such_file": 4}, map[string]int{"new\nlabel": 4})})
	calls, friction := h.kinds(h.project)
	wantRows(t, "the calls", calls,
		`| harness_rule/a\|b\033[2J | (not known to this version) | 2.00 (8 in 4) | - | 2.00 (2026-01-10) | 1 of 1 |`,
		`| harness_rule/no_such_file | (not known to this version) | 1.00 (4 in 4) | - | 1.00 (2026-01-10) | 1 of 1 |`)
	wantRows(t, "the friction", friction,
		`| new\012label | (not known to this version) | 1.00 (4 in 4) | - | 1.00 (2026-01-10) | 1 of 1 |`)
}

// TestReportKindsTwoSources: weeks with facets from two sources say so, in
// whichever week they are. One source, or a table without rows, says nothing.
func TestReportKindsTwoSources(t *testing.T) {
	const line = "\n_The facets of these weeks are from more than one source, "
	h := emptyHome(t)
	save := func(label, source string, friction map[string]int) {
		c := counted(3, nil, friction)
		c.FacetSource = map[string]int{source: 3, "left over": 0}
		h.putCounts(label, map[string]snapshot.ProjectCounts{h.project: c})
	}
	wrong := map[string]int{"wrong_approach": 1}
	save("2026-01-10", "canonical", wrong)
	save("2026-01-17", "canonical", nil)
	if out := h.report("--project", h.project, "--kinds"); strings.Contains(out, line) {
		t.Errorf("one source:\n%s", out)
	}
	save("2026-01-10", "builtin", wrong)
	if out := h.report("--project", h.project, "--kinds"); strings.Count(out, line) != 1 {
		t.Errorf("two sources:\n%s", out)
	}
	save("2026-01-10", "builtin", nil)
	if out := h.report("--project", h.project, "--kinds"); strings.Contains(out, line) {
		t.Errorf("two sources and no friction:\n%s", out)
	}
}

// TestReportKindsOrder: by the rate of the latest week, then by the highest,
// then by name, and the same every time.
func TestReportKindsOrder(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: counted(4, nil,
		map[string]int{"other": 8, "buggy_code": 4, "wrong_approach": 4, "tool_failed": 1})})
	h.putCounts("2026-01-17", map[string]snapshot.ProjectCounts{h.project: counted(4, nil,
		map[string]int{"tool_failed": 2, "slow_or_verbose": 1})})
	order := func(want ...string) {
		t.Helper()
		for range 10 {
			_, friction := h.kinds(h.project)
			var got []string
			for _, row := range friction {
				got = append(got, strings.Fields(row)[1])
			}
			wantRows(t, "the order", got, want...)
		}
	}
	order("tool_failed", "slow_or_verbose", "other", "buggy_code", "wrong_approach")
	// Without a rate in the latest week the highest decides, and a kind that
	// has neither is last, after one whose highest is 0.
	h.putCounts("2026-01-24", map[string]snapshot.ProjectCounts{h.project: counted(2, nil, map[string]int{"context_loss": 2})})
	order("other", "buggy_code", "wrong_approach", "tool_failed", "slow_or_verbose", "context_loss")
	// So it does where a damaged file holds less than none.
	h.putCounts("2026-01-24", map[string]snapshot.ProjectCounts{h.project: counted(4, nil,
		map[string]int{"other": -3, "tool_failed": -1, "buggy_code": 1, "wrong_approach": 1, "slow_or_verbose": 1})})
	order("buggy_code", "wrong_approach", "slow_or_verbose", "other", "tool_failed")

	// The name is the one that is printed, and two kinds may print the same.
	h = emptyHome(t)
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{h.project: counted(4,
		map[string]int{"shell_error/command_not_found": 4, editKind: 4, "edit_before_read": 4}, nil)})
	for range 20 {
		calls, _ := h.kinds(h.project)
		const cells = " | 1.00 (4 in 4) | - | 1.00 (2026-01-10) | 1 of 1 |"
		wantRows(t, "the calls", calls, "| command_not_found | ran a command that is not there"+cells,
			"| edit_before_read | (not known to this version)"+cells, "| edit_before_read | edited a file before reading it"+cells)
	}
}

// TestReportKindsWords: every kind this version counts has words. The names of
// failed calls are read from the rules that give them.
func TestReportKindsWords(t *testing.T) {
	calls, friction := kindNames()
	for _, label := range taxonomy.Frictions {
		if k := friction[label]; k.name != label || k.words == "" {
			t.Errorf("no words for the friction %s", label)
		}
	}
	if len(friction) != len(taxonomy.Frictions) {
		t.Errorf("%d friction labels have words, %d exist", len(friction), len(taxonomy.Frictions))
	}
	src := readFile(t, filepath.Join("..", "..", "internal", "failures", "classify.go"))
	rule := regexp.MustCompile(`(?m)^\t\{".*", "([a-z_]+)"\},$`)
	n := 1 // the denied command
	for list, class := range map[string]string{"harnessMarkers": "harness_rule", "shellSignatures": "shell_error"} {
		_, body, _ := strings.Cut(src, "var "+list+" = ")
		body, _, _ = strings.Cut(body, "\n}\n")
		names := map[string]bool{}
		for _, m := range rule.FindAllStringSubmatch(body, -1) {
			names[m[1]] = true
		}
		if len(names) < 4 {
			t.Fatalf("%s: read only %v", list, names)
		}
		n += len(names)
		for name := range names {
			if k := calls[class+"/"+name]; k.name != name || k.words == "" {
				t.Errorf("no words for %s/%s", class, name)
			}
		}
	}
	if k := calls[deniedKind]; len(calls) != n || k.name != "denied_command" || k.words == "" {
		t.Errorf("%d kinds of calls have words, want %d, and the denied command is %+v", len(calls), n, k)
	}
}

// TestReportKindsRefused: --kinds needs a project, is no page, and keeps the
// refusals and the errors of --project. Nothing is printed.
func TestReportKindsRefused(t *testing.T) {
	h := emptyHome(t)
	h.put("2026-01-10", 7, map[string]int{h.project: 3})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--kinds"}, "--kinds says what goes wrong in one project and needs --project DIR"},
		{[]string{"--kinds", "--html"}, "needs --project DIR"},
		{[]string{"--kinds", "--project", h.project, "--html"}, "the page comes from report --project DIR --html, without --kinds"},
		{[]string{"--kinds", "--project", h.project, "--trend"}, "cannot be used with --trend"},
		{[]string{"--kinds", "--project", ""}, "--project needs a directory"},
		{[]string{"--kinds", "--project", h.work("nothing")}, "no saved week has a session under " + h.work("nothing")},
		{[]string{"--kinds=false"}, ""},
		{[]string{"--kinds=false", "--project", h.project, "--html"}, ""},
		{[]string{"--kinds", "--project", h.project, "--html=false"}, ""},
	} {
		out, err := h.reportErr(c.args...)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("report %v: %v", c.args, err)
		case c.want != "" && (err == nil || out != "" || !strings.Contains(err.Error(), c.want)):
			t.Errorf("report %v: %v, want %q\n%s", c.args, err, c.want, out)
		}
	}
	h = emptyHome(t)
	h.put("2026-01-17", 30, map[string]int{h.project: 3})
	if out, err := h.reportErr("--kinds", "--project", h.project); err == nil || out != "" || !strings.Contains(err.Error(), "no saved week of 7 days in ") {
		t.Errorf("only a window of 30 days: %v\n%s", err, out)
	}
}
