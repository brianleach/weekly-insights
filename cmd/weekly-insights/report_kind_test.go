package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

const projectsHead = "| Project | Latest | Week before | Highest | Weeks with it |\n|---|---:|---:|---:|---:|\n"

// kind is report --kind, and the rows of its table with paths from the home's
// work directory on. Without a table there are none.
func (h *projectHome) kind(name string) (out string, rows []string) {
	h.t.Helper()
	out = h.report("--kind", name)
	_, table, ok := strings.Cut(out, projectsHead)
	if !ok {
		return out, nil
	}
	table, _, _ = strings.Cut(table, "\n\n")
	return out, strings.Split(strings.ReplaceAll(table, h.work("")+string(filepath.Separator), ""), "\n")
}

// names are the projects of rows, in their order.
func names(rows []string) []string {
	var out []string
	for _, r := range rows {
		out = append(out, strings.Split(r, " | ")[0][2:])
	}
	return out
}

type byPath = map[string]snapshot.ProjectCounts

// TestReportKindsDemoEveryProject goes with TestReportKindsDemo: one kind in
// every project, before and after everything but the saved weeks is deleted.
func TestReportKindsDemoEveryProject(t *testing.T) {
	h := emptyHome(t)
	notes, site := h.work("notes"), h.work("site")
	for i, label := range []string{"2026-01-10", "2026-01-17", "2026-01-24", "2026-01-31"} {
		at := in(t, label)
		for n := range 4 {
			var demo, note []failure
			if n < i {
				demo = append(demo, editBeforeRead)
			}
			if n < 2-i {
				note = append(note, editBeforeRead)
			}
			friction := map[string]int{}
			if n == 0 {
				friction["wrong_approach"] = 1 + i
			}
			h.add(h.project, at, friction, demo...)
			h.add(notes, at, map[string]int{"wrong_approach": 1}, note...)
			h.add(site, at, nil, missingPath)
		}
		h.save(label)
		t.Logf("saved the week that ends on %s", label)
	}
	both := func() string {
		var b strings.Builder
		for _, name := range []string{"edit_before_read", "wrong_approach"} {
			out, _ := h.kind(name)
			t.Logf("$ weekly-insights report --kind %s\n%s", name, strings.ReplaceAll(out, h.home, "$HOME"))
			b.WriteString(out)
		}
		return b.String()
	}

	before := both()
	out, rows := h.kind("edit_before_read")
	wantRows(t, "edit_before_read", rows,
		"| demo-app | 2.25 (9 in 4) | 1.50 (6 in 4) | 2.25 (2026-01-31) | 3 of 4 |",
		"| notes | 0.00 (0 in 4) | 0.00 (0 in 4) | 1.50 (2026-01-10) | 2 of 4 |")
	if !strings.Contains(out, "\nNot listed: 1 project had none in the weeks that could be read.\n") {
		t.Errorf("the third project is not counted:\n%s", out)
	}
	_, rows = h.kind("wrong_approach")
	wantRows(t, "wrong_approach", rows,
		"| demo-app | 1.00 (4 in 4) | 0.75 (3 in 4) | 1.00 (2026-01-31) | 4 of 4 |",
		"| notes | 1.00 (4 in 4) | 1.00 (4 in 4) | 1.00 (2026-01-31) | 4 of 4 |")

	for _, dir := range []string{filepath.Join(h.claude, "projects"), filepath.Join(h.root, "session-meta"),
		filepath.Join(h.root, "weekly-facets"), h.project, notes, site} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("deleted the transcripts, the metadata, the facets and the project directories")
	saved := tree(t, h.home)
	if after := both(); after != before {
		t.Fatalf("the output changed:\n%s", after)
	}
	if fmt.Sprint(tree(t, h.home)) != fmt.Sprint(saved) {
		t.Error("the report wrote something")
	}
	t.Log("byte-identical")
}

// TestReportKindText: the whole output for one kind.
func TestReportKindText(t *testing.T) {
	h := emptyHome(t)
	odd := h.work("it's")
	h.put("2026-01-20", 30, map[string]int{odd: 3})
	h.putCounts("2026-01-10", byPath{odd: counted(4, map[string]int{editKind: 1}, nil)})
	h.putCounts("2026-01-17", byPath{odd: counted(4, map[string]int{editKind: 6}, nil)})
	out, _ := h.kind("edit_before_read")
	want := "# Where it goes wrong: edit_before_read\n\n" +
		"Claude edited a file before reading it. It is an avoidable failed call.\n" +
		"2 saved weeks. The latest is 2026-01-17, the saved week before it 2026-01-10.\n" +
		"1 saved window of another length is left out.\n\n" + projectsHead +
		"| " + odd + " | 1.50 (6 in 4) | 0.25 (1 in 4) | 1.50 (2026-01-17) | 2 of 2 |\n\n" +
		"_1.50 (6 in 4) is 6 in 4 sessions, 1.50 per session. Calls are counted in the sessions whose transcript was read, " +
		"friction in those with facets, and a rate needs 3 of them. Weeks that overlap share sessions, so nothing is added up over weeks._\n\n" +
		"For every kind in the first of them: weekly-insights report --project " + coach.ShellQuote(odd) + " --kinds\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

// TestReportKindEqualsTheProjects: every row has the cells that report
// --project --kinds has for that project and kind, with every word for a gap.
func TestReportKindEqualsTheProjects(t *testing.T) {
	h := emptyHome(t)
	dirs := []string{h.project, h.project + "-old", h.work("notes")}
	c := func(n, edits, denied int) snapshot.ProjectCounts {
		p := counted(n, map[string]int{editKind: edits, pathKind: 1}, map[string]int{"wrong_approach": edits})
		p.Failed, p.Avoidable = p.Failed+denied, p.Avoidable+denied
		return p
	}
	unread, bare := c(4, 0, 0), c(5, 2, 0)
	unread.TranscriptsRead, unread.Failed, unread.Avoidable, unread.Known = 0, 0, 0, nil
	bare.FacetSource, bare.Friction = nil, nil
	h.putCounts("2026-01-03", byPath{dirs[0]: c(3, 1, 0), dirs[1]: c(3, 2, 1)})
	h.without("2026-01-03", "by_project")
	h.putCounts("2026-01-10", byPath{dirs[0]: c(4, 1, 2), filepath.Join(dirs[0], "web"): c(3, 1, 0), dirs[1]: c(5, 9, 0), dirs[2]: c(2, 2, 0)})
	h.putCounts("2026-01-31", byPath{dirs[0]: unread, dirs[1]: bare, dirs[2]: c(4, 1, 1)})
	h.putCounts("2026-02-07", byPath{dirs[0]: c(6, 3, 0), dirs[1]: c(2, 1, 1)})
	h.editCounts("2026-02-07", dirs[0], func(p *snapshot.ProjectCounts) { p.Avoidable-- })

	want := map[string][]string{} // by kind, the rows of --kinds with the project for the kind
	for _, dir := range dirs {
		calls, friction := h.kinds(dir)
		for _, row := range slices.Concat(calls, friction) {
			cells := strings.SplitN(row, " | ", 3)
			name := strings.TrimPrefix(cells[0], "| ")
			want[name] = append(want[name], "| "+filepath.Base(dir)+" | "+cells[2])
		}
	}
	if len(want) != 4 {
		t.Fatalf("kinds %v, want 4", slices.Sorted(maps.Keys(want)))
	}
	for name, rows := range want {
		_, got := h.kind(name)
		slices.Sort(got)
		slices.Sort(rows)
		wantRows(t, name, got, rows...)
	}
	all := fmt.Sprint(want)
	for _, word := range []string{"not known", "no sessions", "no facets", "- (1 in 2)"} {
		if !strings.Contains(all, word) {
			t.Errorf("no cell says %q:\n%s", word, all)
		}
	}
}

// TestReportKindGapWords: the words of the weeks that the latest cells cannot
// show in TestReportKindEqualsTheProjects.
func TestReportKindGapWords(t *testing.T) {
	h := emptyHome(t)
	one := byPath{h.project: counted(4, map[string]int{editKind: 2}, nil)}
	h.putCounts("2026-01-10", one)
	_, rows := h.kind("edit_before_read")
	wantRows(t, "one week", rows, "| demo-app | 0.50 (2 in 4) | - | 0.50 (2026-01-10) | 1 of 1 |")
	h.putCounts("2026-01-31", one)
	_, rows = h.kind("edit_before_read")
	wantRows(t, "an unsaved stretch", rows, "| demo-app | 0.50 (2 in 4) | no week saved | 0.50 (2026-01-31) | 2 of 2 |")
	h.without("2026-01-31", "by_project")
	_, rows = h.kind("edit_before_read")
	wantRows(t, "an older version", rows, "| demo-app | not saved | no week saved | 0.50 (2026-01-10) | 1 of 1 |")
}

// TestReportKindRefused: --kind goes with no other flag, and a name it does not
// know is answered with those it does.
func TestReportKindRefused(t *testing.T) {
	h := emptyHome(t)
	if _, err := h.reportErr("--kind", "edit_before_read"); err == nil || !strings.Contains(err.Error(), "no snapshots in ") {
		t.Errorf("nothing saved: %v", err)
	}
	h.put("2026-01-17", 30, map[string]int{h.project: 3})
	if out, err := h.reportErr("--kind", "edit_before_read"); err == nil || out != "" ||
		!strings.Contains(err.Error(), "no saved week of 7 days in ") || !strings.Contains(err.Error(), "(1 saved of another length)") {
		t.Errorf("only a window of 30 days: %v\n%s", err, out)
	}
	h.put("2026-01-10", 7, map[string]int{h.project: 3})
	const k = "edit_before_read"
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--kind", ""}, "--kind needs a name"},
		{[]string{"--kind", k, "--project", h.project}, "cannot be used with --project: report --project DIR --kinds has every kind"},
		{[]string{"--kind", k, "--kinds"}, "cannot be used with --kinds: report --project DIR --kinds has every kind"},
		{[]string{"--kind", k, "--html"}, "cannot be used with --html"},
		{[]string{"--kind", k, "--trend"}, "cannot be used with --trend"},
		{[]string{"--kind", k, "--current", "2026-01-10"}, "cannot be used with --current"},
		{[]string{"--kind", k, "--previous", "2026-01-10"}, "cannot be used with --previous"},
		{[]string{"--kind", k, "--out", h.home}, "cannot be used with --out"},
		{[]string{"--kind", "edit_before"}, `no rule has a kind "edit_before"`},
		{[]string{"--kind", k, "--kinds=false"}, ""},
		{[]string{"--kind", k, "--html=false"}, ""},
		{[]string{"--kind", k, "--trend=false"}, ""},
	} {
		out, err := h.reportErr(c.args...)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("report %v: %v", c.args, err)
		case c.want != "" && (err == nil || out != "" || !strings.Contains(err.Error(), c.want)):
			t.Errorf("report %v: %v, want %q\n%s", c.args, err, c.want, out)
		}
	}
}

// TestReportKindNames: every name this version counts can be asked for, is in
// the error for another name and in the README, and is a call or friction, never both.
func TestReportKindNames(t *testing.T) {
	h := emptyHome(t)
	h.put("2026-01-10", 7, map[string]int{h.project: 3})
	_, err := h.reportErr("--kind", "nothing")
	if err == nil || !strings.Contains(err.Error(), `"nothing"`) {
		t.Fatalf("an unknown name: %v", err)
	}
	_, list, _ := strings.Cut(err.Error(), "\navoidable failed calls: ")
	callList, frictionList, _ := strings.Cut(list, "\nfriction: ")
	_, readme, _ := strings.Cut(readFile(t, filepath.Join("..", "..", "README.md")), "\nNAME is a name as")
	readme, _, _ = strings.Cut(readme, "\nAny other name")
	calls, friction := kindNames()
	seen := map[string]bool{}
	for i, kinds := range []map[string]kindName{calls, friction} {
		listed := strings.Split([]string{callList, frictionList}[i], ", ")
		if !slices.IsSorted(listed) || len(listed) != len(kinds) {
			t.Errorf("the list is not sorted or not whole: %v", listed)
		}
		for _, k := range kinds {
			if seen[k.name] {
				t.Errorf("two kinds are called %s", k.name)
			}
			seen[k.name] = true
			if !slices.Contains(listed, k.name) || !strings.Contains(readme, "`"+k.name+"`") {
				t.Errorf("%s is not in the error or not in the README", k.name)
			}
			sort := []string{"It is an avoidable failed call.", "It is friction."}[i]
			if out, _ := h.kind(k.name); !strings.Contains(out, "\nClaude "+k.words+". "+sort+"\n") {
				t.Errorf("%s:\n%s", k.name, out)
			}
		}
	}
	if n := strings.Count(readme, "`") / 2; n != len(seen)+1 { // --kinds too
		t.Errorf("the README has %d names, want %d", n-1, len(seen))
	}
}

// TestReportKindUnknownName: a name of another version is found as --kinds
// prints it, before which a name of this version goes.
func TestReportKindUnknownName(t *testing.T) {
	h := emptyHome(t)
	dir := h.work("a|b\x1b[2J")
	h.putCounts("2026-01-10", byPath{dir: counted(4, map[string]int{"harness_rule/a|b\x1b[2J": 8, "edit_before_read": 4, editKind: 2},
		map[string]int{"new\nlabel": 4, "gone": 0})})
	const cells = " | - | 2.00 (2026-01-10) | 1 of 1 |"
	out, rows := h.kind(`harness_rule/a|b\033[2J`)
	wantRows(t, "a call", rows, `| a\|b\033[2J | 2.00 (8 in 4)`+cells)
	if !strings.Contains(out, "this one does not know it. It is an avoidable failed call.\n") || strings.Contains(out, "\x1b") {
		t.Errorf("the words:\n%q", out)
	}
	out, rows = h.kind(`new\012label`)
	if len(rows) != 1 || !strings.Contains(rows[0], "1.00 (4 in 4)") || !strings.Contains(out, "does not know it. It is friction.\n") {
		t.Errorf("friction:\n%s", out)
	}
	if _, rows = h.kind("edit_before_read"); len(rows) != 1 || !strings.Contains(rows[0], "0.50 (2 in 4)") {
		t.Errorf("the name of this version: %v", rows)
	}
	if _, err := h.reportErr("--kind", "gone"); err == nil {
		t.Error("a name nothing was counted for is known")
	}
}

// TestReportKindOrder: by the rate of the latest week, then by the highest, then
// by path. One with too few sessions, or none, comes after all that have a rate,
// and the sessions in no project are last whatever their rate.
func TestReportKindOrder(t *testing.T) {
	h := emptyHome(t)
	c := func(n, edits int) snapshot.ProjectCounts {
		return counted(n, map[string]int{editKind: edits}, nil)
	}
	h.putCounts("2026-01-10", byPath{h.work("b"): c(4, 1), h.work("a"): c(4, 1), h.work("once"): c(4, 8), h.work("higher"): c(4, 3),
		h.work("gone"): c(4, 40), h.work("few"): c(4, 20)})
	h.putCounts("2026-01-17", byPath{h.work("b"): c(4, 2), h.work("a"): c(4, 2), h.work("once"): c(4, 0), h.work("higher"): c(4, 2),
		h.work("first"): c(4, 4), h.work("few"): c(2, 2), h.home: c(3, 90)})
	for range 10 {
		out, rows := h.kind("edit_before_read")
		wantRows(t, "the order", names(rows), "first", "higher", "a", "b", "once", "gone", "few", "(no project)")
		if !strings.HasSuffix(out, " report --project "+coach.ShellQuote(h.work("first"))+" --kinds\n") {
			t.Fatalf("the last line:\n%s", out)
		}
	}
}

var countIn = regexp.MustCompile(`\((\d+) in (\d+)\)`)

// TestReportKindOneRowPerProject: a repository is one row in every week, also in
// one that only has a directory inside it, and no session is in two rows.
func TestReportKindOneRowPerProject(t *testing.T) {
	h := emptyHome(t)
	repo := h.repo("shelf/repo")
	c := func(n int) snapshot.ProjectCounts { return counted(n, map[string]int{editKind: n}, nil) }
	h.putCounts("2026-01-03", byPath{h.work("older"): c(3)})
	h.without("2026-01-03", "by_project")
	h.putCounts("2026-01-10", byPath{filepath.Join(repo, "web"): c(5)})
	h.putCounts("2026-01-17", byPath{repo: c(3), filepath.Join(repo, "api"): c(4), repo + "-two": c(6),
		h.work("shelf"): c(7), h.home: c(8), "": c(9), h.work("older/inside"): c(10)})
	_, rows := h.kind("edit_before_read")
	wantRows(t, "the rows", rows,
		"| older | 1.00 (10 in 10) | no sessions | 1.00 (2026-01-17) | 1 of 1 |",
		"| shelf/repo | 1.00 (7 in 7) | 1.00 (5 in 5) | 1.00 (2026-01-17) | 2 of 2 |",
		"| shelf/repo-two | 1.00 (6 in 6) | no sessions | 1.00 (2026-01-17) | 1 of 1 |",
		"| (no project) | 1.00 (24 in 24) | no sessions | 1.00 (2026-01-17) | 1 of 1 |")
	sum := 0
	for _, r := range rows {
		n, _ := strconv.Atoi(countIn.FindStringSubmatch(r)[2])
		sum += n
	}
	if sum != 3+4+6+7+8+9+10 {
		t.Errorf("the rows have %d sessions of the latest week", sum)
	}
}

// TestReportKindNotListed: the projects without a row are counted, those that
// had none apart from those that could not be read.
func TestReportKindNotListed(t *testing.T) {
	h := emptyHome(t)
	edits, wrong := map[string]int{editKind: 2}, map[string]int{"wrong_approach": 2}
	h.putCounts("2026-01-10", byPath{h.project: counted(4, edits, wrong)})
	for _, name := range []string{"edit_before_read", "wrong_approach"} {
		if out, _ := h.kind(name); strings.Contains(out, "Not listed") {
			t.Errorf("every project has a row:\n%s", out)
		}
	}
	bare := counted(4, nil, nil)
	bare.FacetSource = nil
	week := byPath{h.project: counted(4, edits, wrong), h.work("clean"): counted(4, nil, nil), h.work("clean-two"): counted(1, nil, nil),
		h.work("bare"): bare, h.work("unread"): {Sessions: 4}, h.home: counted(4, nil, nil)}
	h.putCounts("2026-01-10", week)
	for name, want := range map[string]string{
		"edit_before_read": "\n\nNot listed: 3 projects had none in the weeks that could be read, and 1 project had no week that could be read for it.\n\n_",
		"wrong_approach":   "\n\nNot listed: 2 projects had none in the weeks that could be read, and 2 projects had no week that could be read for it.\n\n_",
		"no_such_file":     "\n\nNone in the weeks that could be read.\n\nNot listed: 4 projects had none in the weeks that could be read, and 1 project had no week that could be read for it.\n\n_",
	} {
		if out, _ := h.kind(name); !strings.Contains(out, want) {
			t.Errorf("%s:\n%s\nwant %s", name, out, want)
		}
	}
	h = emptyHome(t)
	h.putCounts("2026-01-10", byPath{h.work("unread"): {Sessions: 4}})
	if out, _ := h.kind("edit_before_read"); !strings.Contains(out, "\n\nNo week could be read.\n\nNot listed: 1 project had no week that could be read for it.\n\n_") {
		t.Errorf("nothing read:\n%s", out)
	}
}

// TestReportKindNoProject: with sessions in no project alone there is a row and
// no next command, and with no row there is neither.
func TestReportKindNoProject(t *testing.T) {
	h := emptyHome(t)
	h.putCounts("2026-01-10", byPath{h.home: counted(4, map[string]int{editKind: 2}, nil)})
	out, rows := h.kind("edit_before_read")
	wantRows(t, "the rows", rows, "| (no project) | 0.50 (2 in 4) | - | 0.50 (2026-01-10) | 1 of 1 |")
	none, rows := h.kind("no_such_file")
	if len(rows) != 0 || !strings.Contains(none, "\n\n"+noneSeen+"\n\n_") {
		t.Errorf("a kind no week has:\n%s", none)
	}
	if strings.Contains(out+none, "For every kind") || strings.Contains(out+none, "Not listed") {
		t.Errorf("no project is listed or left out:\n%s\n%s", out, none)
	}
}

// TestReportKindDenied: the denied command is what the names leave over, and
// where a damaged file has more names than calls it is not known.
func TestReportKindDenied(t *testing.T) {
	h := emptyHome(t)
	c := counted(4, map[string]int{editKind: 2}, nil)
	c.Avoidable = 5
	h.putCounts("2026-01-10", byPath{h.project: c})
	c.Avoidable = 1
	h.putCounts("2026-01-17", byPath{h.project: c, h.work("notes"): c})
	out, rows := h.kind("denied_command")
	wantRows(t, "the rows", rows, "| demo-app | not known | 0.75 (3 in 4) | 0.75 (2026-01-10) | 1 of 1 |")
	if !strings.Contains(out, "Not listed: 1 project had no week that could be read for it.") {
		t.Errorf("a count below none is read as none:\n%s", out)
	}
}

// TestReportKindTwoSources: the note is for friction whose facets are from two
// sources in the projects listed, also when each of them has only one.
func TestReportKindTwoSources(t *testing.T) {
	const note = "label friction alike, so a difference between weeks or projects may come from that._\n"
	h := emptyHome(t)
	week := func(source string, friction map[string]int) byPath {
		other := counted(4, map[string]int{editKind: 1}, friction)
		other.FacetSource = map[string]int{source: 4}
		return byPath{h.project: counted(4, map[string]int{editKind: 1}, map[string]int{"other": 1}), h.work("notes"): other}
	}
	for _, c := range []struct {
		source   string
		friction map[string]int
		kind     string
		want     int
	}{
		{"builtin", map[string]int{"other": 1}, "other", 1},
		{"builtin", map[string]int{"other": 1}, "edit_before_read", 0},
		{"canonical", map[string]int{"other": 1}, "other", 0},
		{"builtin", nil, "other", 0},
	} {
		h.putCounts("2026-01-10", week(c.source, c.friction))
		if out, _ := h.kind(c.kind); strings.Count(out, note) != c.want {
			t.Errorf("%+v:\n%s", c, out)
		}
	}
}
