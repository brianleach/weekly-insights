package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

const (
	callsHead    = "<h3>Avoidable failed calls by kind</h3>\n"
	frictionHead = "<h3>Friction by kind</h3>\n"
	kindsExplain = "In a table of kinds, "
)

var (
	sentence  = regexp.MustCompile(`^<p>([^<]*)</p>\n`)
	proposal  = regexp.MustCompile(`<h3>[^\n]*<span class="muted">|<p class="muted">nothing new to propose`)
	chartName = regexp.MustCompile(`<div class="chart-title kind-title">([^\n]*)</div>`)
)

// kindParts are the two parts of a section that say what goes wrong by kind.
func kindParts(t *testing.T, section string) (calls, friction string) {
	t.Helper()
	if at := proposal.FindStringIndex(section); at != nil {
		section = section[:at[0]]
	}
	_, calls, ok := strings.Cut(section, callsHead)
	calls, friction, ok2 := strings.Cut(calls, frictionHead)
	if !ok || !ok2 {
		t.Fatalf("no kinds in the section:\n%s", section)
	}
	return calls, friction
}

// partRows are the rows of one part as the text has them, or its sentence.
func partRows(t *testing.T, part string) []string {
	t.Helper()
	if m := sentence.FindStringSubmatch(part); m != nil {
		return []string{m[1]}
	}
	return pageRows(t, part)
}

func partCharts(part string) []string { return strings.Split(part, "<svg ")[1:] }

// kindsOf is projectKinds for dir over what is saved, and the section it makes.
func (h *projectHome) kindsOf(dir string) (k report.ProjectKinds, calls, friction string) {
	h.t.Helper()
	snaps, err := listSaved(h.paths())
	if err != nil {
		h.t.Fatal(err)
	}
	history, _, _ := projectHistory(snaps, dir)
	k = projectKinds(snaps, dir, history)
	calls, friction = kindParts(h.t, report.KindsSection(k))
	return k, calls, friction
}

// addWhole is add with every field that week asks of a session's facets.
func (w *weekProjects) addWhole(project string, at time.Time, friction map[string]int, fails ...failure) {
	w.t.Helper()
	w.add(project, at, nil, fails...)
	w.facets(w.sessions, map[string]any{"session_id": sessionID(w.sessions), "underlying_goal": "fix", "goal_categories": map[string]int{"bug_fixing": 1},
		"outcome": "fully_achieved", "user_satisfaction_counts": map[string]int{"satisfied": 1}, "claude_helpfulness": "very_helpful",
		"session_type": "single_task", "friction_counts": friction, "primary_success": "none", "brief_summary": "fixed"})
}

// TestWeekKindsEqualTheReport: a section has the line, the rows and the note of
// report --project --kinds for its directory, straight after the history, and a
// sibling whose name starts the same has its own. What the cells mean is said
// once for all of them.
func TestWeekKindsEqualTheReport(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	w.addWhole(app, in(t, w.label(2)), map[string]int{"wrong_approach": 2, "buggy_code": 1}, missingPath, deniedCompound)
	w.addWhole(w.work("demo-app-old"), in(t, w.label(2)), map[string]int{"context_loss": 1})
	w.editCounts(w.label(1), app, func(c *snapshot.ProjectCounts) {
		c.FacetSource, c.Friction = map[string]int{"builtin": 4}, map[string]int{"wrong_approach": 2}
	})
	page := w.page()
	for name, mixed := range map[string]int{"demo-app": 1, "notes": 0, "demo-app-old": 0} {
		dir := w.work(name)
		s := pageSection(t, page, dir)
		calls, friction := kindParts(t, s)
		text := w.report("--project", dir, "--kinds")
		wantCalls, wantFriction := kindRows(t, text)
		wantRows(t, name+", the calls", partRows(t, calls), wantCalls...)
		wantRows(t, name+", the friction", partRows(t, friction), wantFriction...)
		line := strings.Split(text, "\n")[2]
		if !strings.HasPrefix(line, "5 saved weeks. The latest is "+w.label(2)) || !strings.Contains(s, "</table>\n<p>"+line+"</p>\n"+callsHead) {
			t.Errorf("%s: %q is not between the history and the kinds:\n%s", name, line, s)
		}
		const note = "The facets of these weeks are from more than one source"
		if n := strings.Count(friction, "</table>\n<p class=\"muted\">"+note); n != mixed || strings.Count(s, note) != mixed {
			t.Errorf("%s: the note about two sources is there %d times, want %d:\n%s", name, n, mixed, s)
		}
	}
	for what, n := range map[string]int{kindsExplain: 1, "Each chart has its own scale.": 1, ".kinds td:nth-child(2)": 1, callsHead: 3, "<script": 0} {
		if got := strings.Count(page, what); got != n {
			t.Errorf("%q is on the page %d times, want %d", what, got, n)
		}
	}
}

// TestWeekKindsUnsavedStretch: a kind has one cell for each row of the history,
// the stretch nobody saved included, and its chart breaks there.
func TestWeekKindsUnsavedStretch(t *testing.T) {
	w := fiveWeeks(t)
	if err := os.Remove(filepath.Join(w.root, "weekly", snapshot.FileName(w.label(0), 7))); err != nil {
		t.Fatal(err)
	}
	app := w.work("demo-app")
	calls, _ := kindParts(t, pageSection(t, w.page(), app))
	charts := partCharts(calls)
	if len(charts) != 1 || strings.Count(charts[0], "<polyline") != 2 || strings.Count(charts[0], "<circle") != 4 {
		t.Errorf("want one chart of two lines and four points:\n%s", calls)
	}
	k, _, _ := w.kindsOf(app)
	wantRows(t, "the cells", k.Calls.Rows[0].Rates, "1.50", "1.20", report.NoWeekSaved, "0.75", "1.50")
	if len(k.Weeks) != 5 {
		t.Errorf("%d rows in the history, want 5", len(k.Weeks))
	}
}

// TestWeekKindsPoints: only a week that was read and has enough sessions gives a
// point, and one that had none gives a point at 0.
func TestWeekKindsPoints(t *testing.T) {
	h := emptyHome(t)
	bad := func(n int) snapshot.ProjectCounts {
		return counted(n, map[string]int{editKind: n}, map[string]int{"wrong_approach": n})
	}
	unread := bad(4)
	unread.TranscriptsRead, unread.Failed, unread.Avoidable, unread.Known = 0, 0, 0, nil
	bare := bad(4)
	bare.FacetSource, bare.Friction = nil, nil
	damaged := bad(4)
	damaged.Known, damaged.Avoidable, damaged.Friction = map[string]int{editKind: -4}, -4, map[string]int{"wrong_approach": -1}
	for i, c := range []snapshot.ProjectCounts{bad(4), unread, bare, bad(2), damaged, counted(4, nil, nil), bad(5)} {
		h.putCounts(time.Date(2026, 1, 10+7*i, 0, 0, 0, 0, time.UTC).Format(labelDate), map[string]snapshot.ProjectCounts{h.project: c})
	}
	h.without("2026-01-10", "by_project")
	k, calls, friction := h.kindsOf(h.project)
	wantRows(t, "the calls", k.Calls.Rows[0].Rates, "not saved", "not known", "1.00", "-", "not known", "0.00", "1.00")
	wantRows(t, "the friction", k.Friction.Rows[0].Rates, "not saved", "1.00", "no facets", "-", "not known", "0.00", "1.00")
	for what, part := range map[string]string{"the calls": calls, "the friction": friction} {
		if strings.Count(part, "<circle") != 3 || !strings.Contains(part, "<title>Feb 14: 0</title>") {
			t.Errorf("%s: want three points, one of them 0 on Feb 14:\n%s", what, part)
		}
	}
}

// TestWeekKindsFirstOnes: the first four kinds of calls and the first two of
// friction have a chart, every kind has a row, and one without a rate in any week
// has no chart: here it was counted in two sessions only, and less than none is
// from a damaged file.
func TestWeekKindsFirstOnes(t *testing.T) {
	h := emptyHome(t)
	calls := map[string]int{}
	for i, name := range []string{"a", "b", "c", "d", "e", "f"} {
		calls["shell_error/"+name] = 10 - i
	}
	h.putCounts("2026-01-10", map[string]snapshot.ProjectCounts{
		h.project:       counted(4, calls, map[string]int{"wrong_approach": 3, "buggy_code": 2, "other": 1}),
		h.work("notes"): counted(4, map[string]int{editKind: 1, pathKind: -1}, map[string]int{"other": -1})})
	h.putCounts("2026-01-17", map[string]snapshot.ProjectCounts{
		h.work("notes"): counted(2, map[string]int{pathKind: 2}, map[string]int{"other": 2})})
	titles := func(part string) (out []string) {
		for _, m := range chartName.FindAllStringSubmatch(part, -1) {
			out = append(out, m[1])
		}
		return out
	}
	check := func(what, part string, rows int, want ...string) {
		t.Helper()
		wantRows(t, what, titles(part), want...)
		if got := partRows(t, part); len(got) != rows || len(partCharts(part)) != len(want) {
			t.Errorf("%s: %d charts and %d rows, want %d and %d", what, len(partCharts(part)), len(got), len(want), rows)
		}
	}
	const unknown = ": (not known to this version)"
	_, c, f := h.kindsOf(h.project)
	check("six calls", c, 6, "shell_error/a"+unknown, "shell_error/b"+unknown, "shell_error/c"+unknown, "shell_error/d"+unknown)
	check("three frictions", f, 3, "wrong_approach: went at the task the wrong way", "buggy_code: wrote code that did not work")
	if !strings.Contains(f, "<title>buggy_code: wrote code that did not work, per session</title>") {
		t.Errorf("the chart has no title:\n%s", f)
	}
	_, c, f = h.kindsOf(h.work("notes"))
	check("a kind without a rate", c, 2, "edit_before_read: edited a file before reading it")
	if !slices.ContainsFunc(partRows(t, f), func(r string) bool { return strings.Contains(r, "| - (2 in 2) |") }) || strings.Contains(f, "charts-row") {
		t.Errorf("no kind has a rate, so want a row and no chart:\n%s", f)
	}
}

// TestWeekKindsLineAgreesWithTheHistory: with last week's sessions deleted its
// saved week still gives the word, the counts at the top and the step's reason.
// Without that saved week, or with no session of the project in it, the disk does.
func TestWeekKindsLineAgreesWithTheHistory(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	const higher = "<p><b>higher</b> than the week before</p>"
	check := func(what, counts, word string) {
		t.Helper()
		m, dir, err := w.run("--replace")
		if err != nil {
			t.Fatal(err)
		}
		if got := stepNamed(t, m, "projects").Reason; !strings.HasSuffix(got, "; "+counts) {
			t.Errorf("%s: reason %q, want it to end with %q", what, got, counts)
		}
		page := readFile(t, filepath.Join(dir, "projects.html"))
		if !strings.Contains(page, "<b>Against the week before: "+counts+".</b>") || !strings.Contains(pageSection(t, page, app), word) {
			t.Errorf("%s: no %q or no %q on\n%s", what, counts, word, page)
		}
	}
	const one, none = "1 higher, 0 lower, 0 the same, 2 not compared", "0 higher, 0 lower, 0 the same, 3 not compared"
	check("nothing lost", one, higher)
	week := filepath.Join(w.root, "weekly", snapshot.FileName(w.label(1), 7))
	saved := readFile(t, week)
	w.putCounts(w.label(1), map[string]snapshot.ProjectCounts{w.work("notes"): counted(1, nil, nil)})
	check("the project only on disk", one, higher)
	writeFile(t, week, saved)

	w.lose(1, 21, true) // the sessions before the window
	check("last week deleted", one, higher)
	const gone = "<p>not compared with the week before: 0 sessions last week</p>"
	if s := pageSection(t, w.withoutHistory("7"), app); !strings.Contains(s, gone) {
		t.Errorf("saved weeks not listed:\n%s", s)
	}
	if err := os.Remove(week); err != nil {
		t.Fatal(err)
	}
	check("last week deleted and not saved", none, gone)
}

// TestWeekKindsNoOldRate: a saved week with too few transcripts read has no rate,
// also where the disk has one.
func TestWeekKindsNoOldRate(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	w.editCounts(w.label(1), app, func(c *snapshot.ProjectCounts) { c.TranscriptsRead = 2 })
	const want = "<p>not compared with the week before: transcripts missing for 2 of 4 sessions last week</p>"
	if s := pageSection(t, w.page(), app); !strings.Contains(s, want) {
		t.Errorf("no %q in\n%s", want, s)
	}
}

// TestWeekKindsRankedBySaved: the saved week of the window gives each project its
// numbers, its place and its group.
func TestWeekKindsRankedBySaved(t *testing.T) {
	w := newHistoryHome(t)
	at := in(t, w.label(2))
	w.week(w.work("down"), at, 4, 4)
	w.week(w.work("first"), at, 4, 3)
	w.week(w.work("second"), at, 4, 2)
	w.week(w.work("up"), at, 2, 0)
	w.week(w.work("unread"), at, 6, 0)
	w.week(w.work("one"), at, 1, 0)
	w.save(w.label(2))
	set := func(name string, sessions, read, avoidable int) {
		w.editCounts(w.label(2), w.work(name), func(c *snapshot.ProjectCounts) {
			c.Sessions, c.TranscriptsRead, c.Failed, c.Avoidable = sessions, read, avoidable+1, avoidable
		})
	}
	set("down", 5, 2, 12)
	set("first", 4, 4, 1)
	set("up", 3, 3, 2)
	set("unread", 6, 0, 0)
	page := w.steps(loadedOnce(w.paths())).page
	var heads []string
	for _, m := range regexp.MustCompile(`<h2[^>]*>(.*?)</h2>`).FindAllStringSubmatch(page, -1) {
		heads = append(heads, filepath.Base(m[1]))
	}
	wantRows(t, "the sections", heads, "second", "up", "first", "Too few sessions read to rank (fewer than 3)", "down", "unread", "one")
	for name, line := range map[string]string{
		"up":   "<p><b>0.67 avoidable failures per session</b> &middot; 3 sessions &middot; 3 failed calls, 2 avoidable</p>",
		"down": "<p><b>- avoidable failures per session</b> &middot; 5 sessions &middot; 13 failed calls, 12 avoidable</p>",
	} {
		if s := pageSection(t, page, w.work(name)); !strings.Contains(s, line) {
			t.Errorf("no %q in\n%s", line, s)
		}
	}
}

// TestWeekKindsWindowNotSaved: while the window itself is not saved its numbers are
// those on disk, and not those of the saved week before it.
func TestWeekKindsWindowNotSaved(t *testing.T) {
	w := fiveWeeks(t)
	const want = "<p><b>1.50 avoidable failures per session</b> &middot; 6 sessions &middot; 9 failed calls, 9 avoidable</p>\n<p><b>higher</b> than the week before</p>"
	if s := pageSection(t, w.steps(loadedOnce(w.paths())).page, w.work("demo-app")); !strings.Contains(s, want) {
		t.Errorf("no %q in\n%s", want, s)
	}
}

// TestWeekKindsEscaped: a name of another version is no markup in the table, the
// title of its card and its chart.
func TestWeekKindsEscaped(t *testing.T) {
	w := fiveWeeks(t)
	app := w.work("demo-app")
	w.editCounts(w.label(1), app, func(c *snapshot.ProjectCounts) { c.Known = map[string]int{`x/<b>"y"|z`: c.Avoidable} })
	page := w.page()
	calls, _ := kindParts(t, pageSection(t, page, app))
	const name = "x/&lt;b&gt;&#34;y&#34;|z"
	for _, s := range []string{`<td data-label="Kind">` + name + "</td>", `kind-title">` + name + ": ", "<title>" + name + ": "} {
		if strings.Count(calls, s) != 1 {
			t.Errorf("no one %q in\n%s", s, calls)
		}
	}
	if strings.Contains(page, `<b>"y`) || strings.Contains(page, "<script") {
		t.Errorf("markup from a saved name, or a script, on\n%s", page)
	}
}

// kindsDemo has demo-app and notes in five weeks, the first four saved. In
// demo-app edit_before_read rises, no_such_file goes away, one compound command
// is denied and two kinds of friction come up. notes has a week without a session
// and no facets at all. It returns how many sessions the first four weeks have.
func kindsDemo(t *testing.T) (w *weekProjects, before int) {
	t.Helper()
	w = newHistoryHome(t)
	app, notes := w.work("demo-app"), w.work("notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		label := w.label(i - 2)
		if i == 4 {
			before = w.sessions
		}
		for n := range 4 {
			var fails []failure
			if n < i {
				fails = append(fails, editBeforeRead)
			}
			if n < 3-i {
				fails = append(fails, missingPath)
			}
			if i == 3 && n == 0 {
				fails = append(fails, deniedCompound)
			}
			friction := map[string]int{}
			if i >= 2 && n == 0 {
				friction["wrong_approach"] = i
			}
			if i >= 3 && n < 2 {
				friction["slow_or_verbose"] = 1
			}
			w.addWhole(app, in(t, label), friction, fails...)
		}
		if i != 2 {
			w.week(notes, in(t, label), 3+i%2, 1+i%3)
		}
		if i < 4 {
			w.save(label)
		}
	}
	return w, before
}

// TestWeekKindsDemo: the weekly page names and charts what goes wrong in each
// project over five weeks. Then everything the first four were counted from is
// deleted, and each section up to its first proposal is the same, byte for byte.
func TestWeekKindsDemo(t *testing.T) {
	w, before := kindsDemo(t)
	names := []string{"demo-app", "notes"}
	sections := func() map[string]string {
		page := w.page("--replace")
		out := map[string]string{}
		for _, name := range names {
			s := pageSection(t, page, w.work(name))
			at := proposal.FindStringIndex(s)
			if at == nil {
				t.Fatalf("%s: no end of the kinds:\n%s", name, s)
			}
			out[name] = s[:at[0]]
		}
		return out
	}
	show := func(all map[string]string) {
		for _, name := range names {
			var b strings.Builder
			lines := strings.SplitN(all[name], "\n", 4)
			fmt.Fprintf(&b, "%s\n%s\n", lines[1], lines[2])
			calls, friction := kindParts(t, all[name])
			for _, part := range []struct{ name, html string }{{"Avoidable failed calls by kind", calls}, {"Friction by kind", friction}} {
				fmt.Fprintf(&b, "%s\n", part.name)
				titles := chartName.FindAllStringSubmatch(part.html, -1)
				for i, c := range partCharts(part.html) {
					fmt.Fprintf(&b, "  chart %q, %d points\n", titles[i][1], strings.Count(c, "<circle"))
				}
				fmt.Fprintf(&b, "  %s\n", strings.Join(partRows(t, part.html), "\n  "))
			}
			t.Logf("%s in projects.html\n%s", name, b.String())
		}
	}
	was := sections()
	show(was)
	calls, friction := kindParts(t, was["demo-app"])
	wantRows(t, "the calls", partRows(t, calls),
		"| edit_before_read | edited a file before reading it | 3.00 (12 in 4) | 2.25 (9 in 4) | 3.00 ("+w.label(2)+") | 4 of 5 |",
		"| no_such_file | used a path that does not exist | 0.00 (0 in 4) | 0.00 (0 in 4) | 2.25 ("+w.label(-2)+") | 3 of 5 |",
		"| denied_command | ran a compound command that the permission classifier denied | 0.00 (0 in 4) | 0.75 (3 in 4) | 0.75 ("+w.label(1)+") | 1 of 5 |")
	if len(partCharts(calls)) != 3 || len(partCharts(friction)) != 2 {
		t.Errorf("%d and %d charts, want 3 and 2", len(partCharts(calls)), len(partCharts(friction)))
	}

	w.lose(1, before, true)
	for n := 1; n <= before; n++ {
		if err := os.Remove(filepath.Join(w.root, "weekly-facets", sessionID(n)+".json")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	t.Log("deleted the transcripts, the metadata and the facets of the first four weeks")
	now := sections()
	show(now)
	for _, name := range names {
		if now[name] != was[name] {
			t.Fatalf("%s changed:\n%s\nwas\n%s", name, now[name], was[name])
		}
	}
	t.Log("each section is byte-identical up to its first proposal")
}
