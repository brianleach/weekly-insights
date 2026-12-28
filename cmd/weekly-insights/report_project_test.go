package main

import (
	"errors"
	"fmt"
	"html"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/snapshot"
)

const (
	weeksHead   = "| Week | Sessions | Transcripts read | Failed calls | Avoidable | Avoidable per session |\n|---|---:|---:|---:|---:|---:|\n"
	noWeekCells = "no week saved | no week saved | no week saved | no week saved | no week saved |"
)

// in is a time in the week that ends on label.
func in(t *testing.T, label string) time.Time {
	t.Helper()
	end, err := time.Parse("2006-01-02", label)
	if err != nil {
		t.Fatal(err)
	}
	return end.AddDate(0, 0, -2).Add(10 * time.Hour)
}

// reportErr is report with its error, and what it printed.
func (h *projectHome) reportErr(args ...string) (string, error) {
	h.t.Helper()
	return captureStdout(h.t, func() error { return cmdReport(append([]string{"--root", h.root}, args...)) })
}

// weekRows are the rows of the text of report --project, without the head.
func weekRows(t *testing.T, out string) []string {
	t.Helper()
	_, table, ok := strings.Cut(out, weeksHead)
	if !ok {
		t.Fatalf("no table of weeks:\n%s", out)
	}
	table, _, _ = strings.Cut(table, "\n\n")
	return strings.Split(table, "\n")
}

var (
	pageRow  = regexp.MustCompile(`(?s)<tr>(<td.*?)</tr>`)
	pageCell = regexp.MustCompile(`(?s)<td data-label="[^"]*">(.*?)</td>`)
)

// pageRows are the rows of the table on the page, written as the text has them.
func pageRows(t *testing.T, page string) []string {
	t.Helper()
	var rows []string
	for _, r := range pageRow.FindAllStringSubmatch(page, -1) {
		var cells []string
		for _, c := range pageCell.FindAllStringSubmatch(r[1], -1) {
			cells = append(cells, html.UnescapeString(c[1]))
		}
		rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
	}
	return rows
}

// byWeek is report --project for dir, as text and as the page. The table on
// the page has the rows of the text.
func (h *projectHome) byWeek(dir string) (text, page string) {
	h.t.Helper()
	text, page = h.report("--project", dir), h.report("--project", dir, "--html")
	wantRows(h.t, "the table on the page", pageRows(h.t, page), weekRows(h.t, text)...)
	return text, page
}

// put writes a saved window that ends on label, as aggregate would, with these
// sessions for each path, all of them read and none failed. No path at all is
// a week without sessions.
func (h *projectHome) put(label string, days int, sessions map[string]int) {
	h.t.Helper()
	s := snapshot.Snapshot{Window: snapshot.Window{Label: label, Days: days},
		Projects: map[string]int{}, ByProject: map[string]snapshot.ProjectCounts{}}
	for path, n := range sessions {
		s.Projects[path] = n
		s.ByProject[path] = snapshot.ProjectCounts{Sessions: n, TranscriptsRead: n}
	}
	if _, err := snapshot.Save(h.paths(), s); err != nil {
		h.t.Fatal(err)
	}
}

// emptyHome is a home with no saved week.
func emptyHome(t *testing.T) *projectHome {
	t.Helper()
	h := newProjectHome(t)
	if err := os.Remove(filepath.Join(h.root, "weekly", "2026-01-10.json")); err != nil {
		t.Fatal(err)
	}
	return h
}

// fourWeeks has demo-app in four weeks, one of them only in a subdirectory, and
// a sibling whose name starts the same.
func fourWeeks(t *testing.T) *projectHome {
	t.Helper()
	h := newProjectHome(t)
	h.week(h.project, in(t, "2026-01-10"), 4, 2)
	h.week(h.work("demo-app/api"), in(t, "2026-01-10"), 1, 1)
	h.week(h.work("demo-app-old"), in(t, "2026-01-10"), 5, 5)
	h.week(h.project, in(t, "2026-01-17"), 3, 0)
	h.week(h.work("demo-app-old"), in(t, "2026-01-17"), 2, 2)
	h.week(h.work("demo-app/api"), in(t, "2026-01-24"), 2, 2)
	h.week(h.project, in(t, "2026-01-31"), 6, 3)
	for _, label := range []string{"2026-01-10", "2026-01-17", "2026-01-24", "2026-01-31"} {
		h.save(label)
	}
	return h
}

// TestReportProjectEveryWeek: every cell of four weeks. The subdirectory is
// counted, the sibling is not, and a relative DIR is the same project.
func TestReportProjectEveryWeek(t *testing.T) {
	h := fourWeeks(t)
	text, _ := h.byWeek(h.project)
	want := "# Project by week: " + h.project + "\n\n4 saved weeks, oldest first.\n\n" + weeksHead +
		"| 2026-01-10 | 5 | 5 of 5 | 9 | 9 | 1.80 |\n" +
		"| 2026-01-17 | 3 | 3 of 3 | 0 | 0 | 0.00 |\n" +
		"| 2026-01-24 | 2 | 2 of 2 | 6 | 6 | - |\n" +
		"| 2026-01-31 | 6 | 6 of 6 | 9 | 9 | 1.50 |\n" +
		"\n_Avoidable per session counts only the sessions whose transcript was read, and needs 3 of them. Each row is one saved week. Weeks that overlap share sessions, so no total is given._\n"
	if text != want {
		t.Errorf("report --project:\n%s\nwant:\n%s", text, want)
	}
	wantRows(t, "the subdirectory alone", weekRows(t, h.report("--project", h.work("demo-app/api"))),
		"| 2026-01-10 | 1 | 1 of 1 | 3 | 3 | - |",
		"| 2026-01-17 | 0 | no sessions | no sessions | no sessions | no sessions |",
		"| 2026-01-24 | 2 | 2 of 2 | 6 | 6 | - |",
		"| 2026-01-31 | 0 | no sessions | no sessions | no sessions | no sessions |")

	t.Chdir(h.work(""))
	if rel := h.report("--project", "demo-app"); rel != text {
		t.Errorf("a relative DIR prints:\n%s", rel)
	}
}

// TestReportProjectStaysWhenAllIsGone: the text and the page are the same
// without the transcripts, the metadata and the directory itself.
func TestReportProjectStaysWhenAllIsGone(t *testing.T) {
	h := fourWeeks(t)
	text, page := h.byWeek(h.project)
	for _, dir := range []string{filepath.Join(h.claude, "projects"), filepath.Join(h.root, "session-meta"),
		filepath.Join(h.root, "weekly-facets"), h.work("")} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	after, pageAfter := h.byWeek(h.project)
	if after != text || pageAfter != page {
		t.Errorf("the report changed:\n%s", after)
	}
}

// TestReportProjectGapWords: each gap has its word, in the text and on the
// page, and no cell that was not counted holds a digit.
func TestReportProjectGapWords(t *testing.T) {
	h := newProjectHome(t)
	notes := h.work("notes")
	h.week(h.project, in(t, "2026-01-03"), 3, 1)
	h.week(h.project, in(t, "2026-01-10"), 2, 1)
	h.week(notes, in(t, "2026-01-17"), 3, 0)
	h.week(h.project, in(t, "2026-01-24"), 4, 4)
	h.loseTranscripts(h.sessions-4, h.sessions)
	h.week(h.project, in(t, "2026-01-31"), 4, 1)
	h.loseTranscripts(h.sessions-2, h.sessions)
	h.week(h.project, in(t, "2026-02-14"), 3, 1)
	h.week(notes, in(t, "2026-02-21"), 3, 0)
	for _, label := range []string{"2026-01-03", "2026-01-10", "2026-01-17", "2026-01-24", "2026-01-31", "2026-02-14", "2026-02-21"} {
		h.save(label)
	}
	// Older versions wrote a week without by_project, and before that without
	// sources too.
	h.without("2026-01-03", "by_project", "sources")
	h.without("2026-01-10", "by_project")
	h.without("2026-02-21", "by_project")

	text, _ := h.byWeek(h.project)
	rows := weekRows(t, text)
	wantRows(t, "report --project", rows,
		"| 2026-01-03 | 3 | not saved | not saved | not saved | not saved |",
		"| 2026-01-10 | 2 | not saved | not saved | not saved | not saved |",
		"| 2026-01-17 | 0 | no sessions | no sessions | no sessions | no sessions |",
		"| 2026-01-24 | 4 | none of 4 | not known | not known | not known |",
		"| 2026-01-31 | 4 | 2 of 4 | 3 | 3 | - |",
		"| 2026-02-01 to 2026-02-07 | "+noWeekCells,
		"| 2026-02-14 | 3 | 3 of 3 | 3 | 3 | 1.00 |",
		"| 2026-02-21 | 0 | no sessions | no sessions | no sessions | no sessions |")
	for _, row := range rows {
		cells := strings.Split(strings.Trim(row, "| "), " | ")
		from := len(cells)
		switch {
		case cells[1] == "no week saved":
			from = 1
		case cells[2] == "not saved" || cells[2] == "no sessions":
			from = 2
		case strings.HasPrefix(cells[2], "none of"):
			from = 3
		}
		if strings.ContainsAny(strings.Join(cells[from:], " "), "0123456789") {
			t.Errorf("a digit where nothing was counted: %s", row)
		}
	}
}

// TestReportProjectWeeksNobodySaved: one row for each stretch that was not
// saved, with its first and last day, however long it is.
func TestReportProjectWeeksNobodySaved(t *testing.T) {
	h := emptyHome(t)
	three := map[string]int{h.project: 3}
	for _, label := range []string{"1900-01-06", "2026-01-03", "2026-01-17", "2026-02-14", "2026-02-21", "2026-02-28",
		"2026-03-13", "2026-03-xx", "2026-05-02"} {
		h.put(label, 7, three)
	}
	// A half-written file is a week nobody saved.
	writeFile(t, filepath.Join(h.root, "weekly", "2026-02-21.json"), `{"window":{"label":"2026-02-21","days":7},"by_pro`)

	text, _ := h.byWeek(h.project)
	const counted = " | 3 | 3 of 3 | 0 | 0 | 0.00 |"
	wantRows(t, "report --project", weekRows(t, text),
		"| 1900-01-06"+counted,
		"| 1900-01-07 to 2025-12-27 | "+noWeekCells,
		"| 2026-01-03"+counted,
		"| 2026-01-04 to 2026-01-10 | "+noWeekCells,
		"| 2026-01-17"+counted,
		"| 2026-01-18 to 2026-02-07 | "+noWeekCells,
		"| 2026-02-14"+counted,
		"| 2026-02-15 to 2026-02-21 | "+noWeekCells,
		"| 2026-02-28"+counted,
		"| 2026-03-13"+counted, // 13 days apart
		"| 2026-03-xx"+counted, // not a date
		"| 2026-05-02"+counted)
	if !strings.Contains(text, "\n8 saved weeks, oldest first.\n") {
		t.Errorf("the weeks are counted wrong:\n%s", text)
	}
}

// TestReportProjectOtherLengths: a window of another length is left out and
// counted in one line. A length of 0 is a week. Without a week it is an error.
func TestReportProjectOtherLengths(t *testing.T) {
	h := emptyHome(t)
	three := map[string]int{h.project: 3}
	h.put("2026-01-10", 7, three)
	h.put("2026-01-17", 0, three)
	h.put("2026-01-17", 30, map[string]int{h.project: 12})
	text, page := h.byWeek(h.project)
	wantRows(t, "report --project", weekRows(t, text),
		"| 2026-01-10 | 3 | 3 of 3 | 0 | 0 | 0.00 |",
		"| 2026-01-17 | 3 | 3 of 3 | 0 | 0 | 0.00 |")
	const one = "1 saved window of another length is left out."
	if !strings.Contains(text, "\n2 saved weeks, oldest first.\n"+one+"\n") || !strings.Contains(page, one) {
		t.Errorf("no line for the window left out:\n%s", text)
	}
	h.put("2026-01-24", 14, three)
	if text := h.report("--project", h.project); !strings.Contains(text, "\n2 saved windows of another length are left out.\n") {
		t.Errorf("two windows left out:\n%s", text)
	}

	h = emptyHome(t)
	h.put("2026-01-17", 30, three)
	out, err := h.reportErr("--project", h.project)
	if err == nil || out != "" || !strings.Contains(err.Error(), "no saved week of 7 days in ") || !strings.Contains(err.Error(), "(1 saved of another length)") {
		t.Errorf("only a window of 30 days: %v\n%s", err, out)
	}
}

// TestReportProjectChart: a chart has a point only where the table has a
// number. Runs of points around a gap are lines of their own, a single week
// between gaps is a point, and 0 sessions is drawn while its rate is not.
func TestReportProjectChart(t *testing.T) {
	h := emptyHome(t)
	for label, n := range map[string]int{"2026-01-03": 3, "2026-01-10": 4, "2026-01-24": 3, "2026-02-14": 5, "2026-02-21": 6} {
		h.put(label, 7, map[string]int{h.project: n})
	}
	h.put("2026-02-07", 7, map[string]int{h.work("notes"): 2})
	text, page := h.byWeek(h.project)
	wantRows(t, "report --project", weekRows(t, text),
		"| 2026-01-03 | 3 | 3 of 3 | 0 | 0 | 0.00 |",
		"| 2026-01-10 | 4 | 4 of 4 | 0 | 0 | 0.00 |",
		"| 2026-01-11 to 2026-01-17 | "+noWeekCells,
		"| 2026-01-24 | 3 | 3 of 3 | 0 | 0 | 0.00 |",
		"| 2026-01-25 to 2026-01-31 | "+noWeekCells,
		"| 2026-02-07 | 0 | no sessions | no sessions | no sessions | no sessions |",
		"| 2026-02-14 | 5 | 5 of 5 | 0 | 0 | 0.00 |",
		"| 2026-02-21 | 6 | 6 of 6 | 0 | 0 | 0.00 |")

	charts := strings.Split(page, "<svg ")[1:]
	if len(charts) != 2 {
		t.Fatalf("%d charts on the page", len(charts))
	}
	for i, c := range []struct {
		title            string
		lines, points    int
		longest          int // points of the last line
		zeroWeek, noZero bool
	}{
		{"<title>Sessions</title>", 2, 6, 3, true, false},
		{"<title>Avoidable failed calls per session</title>", 2, 5, 2, false, true},
	} {
		svg, _, _ := strings.Cut(charts[i], "</svg>")
		lines := regexp.MustCompile(`<polyline points="([^"]*)"`).FindAllStringSubmatch(svg, -1)
		if !strings.Contains(svg, c.title) || len(lines) != c.lines || strings.Count(svg, "<circle") != c.points {
			t.Fatalf("%s: %d lines and %d points\n%s", c.title, len(lines), strings.Count(svg, "<circle"), svg)
		}
		if first, last := len(strings.Fields(lines[0][1])), len(strings.Fields(lines[1][1])); first != 2 || last != c.longest {
			t.Errorf("%s: lines of %d and %d points", c.title, first, last)
		}
		if got := strings.Contains(svg, "<title>Feb 7: 0</title>"); got != c.zeroWeek {
			t.Errorf("%s: a point for the week without sessions: %v", c.title, got)
		}
		if !strings.Contains(svg, "<title>Jan 24: ") {
			t.Errorf("%s: no point for the single week between two gaps", c.title)
		}
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "http://") && strings.Count(page, "http://") != strings.Count(page, "http://www.w3.org/2000/svg") || strings.Contains(page, "https://") {
		t.Error("the page has a script or a link")
	}
}

// TestReportProjectRefused: what the flag does not take, and a project that is
// in no saved week. Nothing is printed.
func TestReportProjectRefused(t *testing.T) {
	h := emptyHome(t)
	h.put("2026-01-10", 7, map[string]int{h.project: 3, h.project + "-old": 2})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--project", ""}, "--project needs a directory"},
		{[]string{"--project="}, "--project needs a directory"},
		{[]string{"--project", string(filepath.Separator)}, "is the filesystem root"},
		{[]string{"--project", h.claude}, "is the Claude config directory"},
		{[]string{"--project", h.project, "--trend"}, "cannot be used with --trend"},
		{[]string{"--project", h.project, "--current", "2026-01-10"}, "cannot be used with --current"},
		{[]string{"--project", h.project, "--previous", "2026-01-10"}, "cannot be used with --previous"},
		{[]string{"--project", h.project, "--html", "--out", t.TempDir()}, "cannot be used with --out"},
		{[]string{"--project", h.work("nothing")}, "no saved week has a session under " + h.work("nothing") + `: "weekly-insights report" lists the projects of the newest week`},
		{[]string{"--project", h.work("demo")}, "no saved week has a session under "},
		{[]string{"--project", h.work("")}, ""},
	} {
		out, err := h.reportErr(c.args...)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("report %v: %v", c.args, err)
		case c.want != "" && (err == nil || out != "" || !strings.Contains(err.Error(), c.want)):
			t.Errorf("report %v: %v, want %q\n%s", c.args, err, c.want, out)
		}
	}

	// With nothing saved at all the message is that of report.
	h = emptyHome(t)
	_, plain := h.reportErr()
	_, err := h.reportErr("--project", h.project)
	if err == nil || plain == nil || err.Error() != plain.Error() || !strings.Contains(err.Error(), "no snapshots in ") {
		t.Errorf("nothing saved: %v, and report says %v", err, plain)
	}
}

// TestReportProjectSymlink: DIR given as a symlink finds the sessions recorded
// under the real path and those under the link, each once.
func TestReportProjectSymlink(t *testing.T) {
	h := emptyHome(t)
	// The temporary directory may itself be behind a symlink.
	work, err := filepath.EvalSymlinks(h.work(""))
	if err != nil {
		t.Fatal(err)
	}
	realDir, link := filepath.Join(work, "real-app"), h.work("link-app")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, link); err != nil {
		t.Fatal(err)
	}
	h.put("2026-01-10", 7, map[string]int{realDir: 3, filepath.Join(realDir, "api"): 1, link: 2, h.work("notes"): 9})
	wantRows(t, "report --project", weekRows(t, h.report("--project", link)), "| 2026-01-10 | 6 | 6 of 6 | 0 | 0 | 0.00 |")
	wantRows(t, "the real path", weekRows(t, h.report("--project", realDir)), "| 2026-01-10 | 4 | 4 of 4 | 0 | 0 | 0.00 |")
}

// TestReportProjectOddPath: a path with a newline, a pipe, an angle bracket and
// a quote stays one line of text, and is no markup on the page.
func TestReportProjectOddPath(t *testing.T) {
	h := emptyHome(t)
	dir := h.work("a\nb|c<i>d\"e")
	h.put("2026-01-10", 7, map[string]int{dir: 3})
	text, page := h.byWeek(dir)
	printed := h.work(`a\012b|c<i>d"e`)
	if !strings.HasPrefix(text, "# Project by week: "+printed+"\n\n1 saved week, oldest first.\n\n"+weeksHead) {
		t.Errorf("the text:\n%s", text)
	}
	for _, row := range weekRows(t, text) {
		if strings.Count(row, "|") != 7 {
			t.Errorf("a row of %d cells: %s", strings.Count(row, "|")-1, row)
		}
	}
	if !strings.Contains(page, `<code class="project-path">`+html.EscapeString(printed)+"</code>") || strings.Contains(page, "<i>") {
		t.Errorf("the path on the page:\n%s", page)
	}
}

// homeTree is every file under dir with its size, mode and time of change.
func homeTree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrPermission) {
			return nil // listed already, and not to be opened
		}
		if err != nil {
			return err
		}
		fi, err := os.Lstat(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s %d %s %d\n", path, fi.Size(), fi.Mode(), fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestReportProjectWritesNothing: the home has the same files, sizes and times
// after the command as before, and the command opens nothing in DIR.
func TestReportProjectWritesNothing(t *testing.T) {
	h := fourWeeks(t)
	// A file the command must not need: it cannot be read.
	writeFile(t, filepath.Join(h.project, "CLAUDE.md"), "# Rules\n")
	if err := os.Chmod(h.project, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(h.project, 0o700) })
	before := homeTree(t, filepath.Dir(h.project)) + homeTree(t, h.claude)
	text, _ := h.byWeek(h.project)
	if _, err := h.reportErr("--project", h.work("nothing")); err == nil {
		t.Error("a project in no week is not an error")
	}
	if after := homeTree(t, filepath.Dir(h.project)) + homeTree(t, h.claude); after != before {
		t.Errorf("the home changed:\n%s\nbefore:\n%s", after, before)
	}
	if len(weekRows(t, text)) != 4 {
		t.Errorf("the report:\n%s", text)
	}
}
