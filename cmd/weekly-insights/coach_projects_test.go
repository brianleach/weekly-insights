package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

func (h *projectHome) work(name string) string { return filepath.Join(h.home, "work", name) }

func (h *projectHome) repo(name string) string {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Join(h.work(name), ".git"), 0o700); err != nil {
		h.t.Fatal(err)
	}
	return h.work(name)
}

// projectsJSON is coach --projects --json, decoded, with the command's error.
func (h *projectHome) projectsJSON(extra ...string) (projectsReport, error) {
	h.t.Helper()
	out, err := captureStdout(h.t, func() error {
		return cmdCoach(h.args(append([]string{"--projects", "--json"}, extra...)...))
	})
	var rep projectsReport
	if jerr := json.Unmarshal([]byte(out), &rep); jerr != nil {
		h.t.Fatalf("coach --projects --json: %v, %v\n%s", err, jerr, out)
	}
	return rep, err
}

func (h *projectHome) projectsText(extra ...string) (string, error) {
	h.t.Helper()
	return captureStdout(h.t, func() error { return cmdCoach(h.args(append([]string{"--projects"}, extra...)...)) })
}

// TestCoachProjectsMatchesCoachProject is the deciding test: every row has
// the sessions window.Select gives that project and the first proposal worth
// applying of coach --project. The projects are one whose history moves its
// rank, one with a subdirectory and a regressed fix, one with a few sessions
// and one with nothing to propose.
func TestCoachProjectsMatchesCoachProject(t *testing.T) {
	h := newProjectHome(t)
	h.repo("demo-app")
	h.ranking()
	worse := *h
	worse.project = h.repo("worse")
	worse.week(worse.project, baseWeek, 10, 2)
	worse.week(filepath.Join(worse.project, "web"), afterWeek, 6, 5)
	worse.week(worse.project, afterWeek, 4, 1)
	worse.week(h.repo("quiet"), afterWeek, 3, 0)
	worse.week(h.work("small"), afterWeek, 2, 2)
	// Its one fix is in its CLAUDE.md already, so there is nothing to propose.
	if err := os.MkdirAll(h.work("small"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(h.work("small"), "CLAUDE.md"), "- Read a file before editing or overwriting it.\n")
	h.sessions = worse.sessions
	h.stickTwice()
	worse.applyProjectAt()
	if v := worse.check(projectNow); len(v) != 1 || v[0].Outcome != coach.OutcomeRegressed {
		t.Fatalf("worse check %+v", v)
	}

	for _, extra := range [][]string{afterEnd, append([]string{"--no-learn"}, afterEnd...)} {
		rep, err := h.projectsJSON(extra...)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		sessions := 0
		for _, row := range rep.Projects {
			names = append(names, filepath.Base(row.Project))
			sessions += row.Sessions
			r, err := window.Select(h.paths(), window.Options{Days: 7,
				End: time.Date(2026, 1, 24, 23, 59, 59, 0, time.UTC), Project: row.Project})
			if err != nil {
				t.Fatal(err)
			}
			if row.Sessions != len(r.Substantive) {
				t.Errorf("%s: %d sessions, want %d", row.Project, row.Sessions, len(r.Substantive))
			}
			var want *coach.Proposal
			n := 0
			for _, p := range h.coach(append([]string{"--project", row.Project}, extra...)...).Proposals {
				if p.Status == coach.StatusNew || p.Status == coach.StatusReapplySuggested {
					if n++; want == nil {
						want = &p
					}
				}
			}
			if !reflect.DeepEqual(row.Top, want) || row.Proposals != n {
				t.Errorf("%s %v: top %+v of %d, want %+v of %d", row.Project, extra, row.Top, row.Proposals, want, n)
			}
		}
		// worse 18/10, demo-app 12/10, quiet 0/3; small is 6/2 and unranked.
		if got := strings.Join(names, " "); got != "worse demo-app quiet small" || sessions != 25 {
			t.Fatalf("order %q, %d sessions", got, sessions)
		}
		worst, learned, quiet, small := rep.Projects[0], rep.Projects[1], rep.Projects[2], rep.Projects[3]
		if worst.Sessions != 10 || worst.Failures != 18 || worst.Avoidable != 18 || worst.AvoidablePerSession != 1.8 ||
			worst.Top == nil || worst.Top.Status != coach.StatusReapplySuggested {
			t.Errorf("worse %+v", worst)
		}
		wantRule := coach.RuleHarness
		if extra[0] == "--no-learn" {
			wantRule = coach.RuleShell
		}
		if learned.Top == nil || learned.Top.Rule != wantRule {
			t.Errorf("%v: demo-app top %+v, want %s", extra, learned.Top, wantRule)
		}
		if quiet.Top != nil || !quiet.Ranked || small.Ranked || small.Top != nil || small.AvoidablePerSession != 3 {
			t.Errorf("quiet %+v, small %+v", quiet, small)
		}
	}
}

// TestCoachProjectsRanking breaks a tie on the rate by sessions and then by
// path, and ranks by the rate before it is rounded.
func TestCoachProjectsRanking(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.work("c"), baseWeek, 3, 1)
	h.week(h.work("b"), baseWeek, 3, 1)
	// 204 calls over 204 sessions and 201 over 200 both print as 1.00.
	h.week(h.work("d"), baseWeek, 204, 68)
	h.week(h.work("a"), baseWeek, 200, 67)
	rep, err := h.projectsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range rep.Projects {
		names = append(names, filepath.Base(r.Project))
	}
	if got := strings.Join(names, " "); got != "a d b c" || rep.Projects[0].AvoidablePerSession != 1 {
		t.Errorf("order %q", got)
	}
}

// TestCoachProjectsSelectsThroughSel runs with the metadata gone after the
// load: the R2 fix needs the two earlier windows, so a second read of the
// metadata would lose it. Without an end, every project uses the first
// selection's.
func TestCoachProjectsSelectsThroughSel(t *testing.T) {
	h := newProjectHome(t)
	now := time.Now().UTC()
	for w := 0; w < 3; w++ {
		for i := 0; i < 10; i++ {
			friction := map[string]int{}
			if i < 4-w {
				friction["unverified_claim"] = 1
			}
			h.add(h.project, now.AddDate(0, 0, -7*w).Add(-time.Duration(i+1)*time.Hour), friction)
		}
	}
	p := h.paths()
	loaded, err := window.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(p.SessionMeta()); err != nil {
		t.Fatal(err)
	}
	var ends []time.Time
	sel := func(o window.Options) (window.Result, error) {
		r := loaded.Select(o)
		if len(ends) > 0 {
			ends = append(ends, o.End)
		} else {
			ends = append(ends, r.End)
		}
		return r, nil
	}
	rep, err := coachProjectsRun(p, window.Options{Days: 7}, sel, h.home, h.claude, h.reports(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Projects) != 1 || rep.Projects[0].Top == nil || rep.Projects[0].Top.Rule != coach.RuleFriction {
		t.Fatalf("projects %+v", rep.Projects)
	}
	if len(ends) != 4 || !ends[1].Equal(ends[0]) {
		t.Errorf("window ends %v", ends)
	}
}

// TestCoachProjectsText checks the printed page, the grouping it reports and
// that a run leaves the whole home as it was.
func TestCoachProjectsText(t *testing.T) {
	h := newProjectHome(t)
	h.repo("demo-app")
	h.week(h.project, baseWeek, 3, 1)
	h.add(filepath.Join(h.project, "web"), baseWeek, nil, deniedStatus)
	h.add(h.work("notes"), baseWeek, nil)
	if err := os.MkdirAll(h.work("notes"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.add(h.home, baseWeek, nil)
	h.add(h.work(""), baseWeek, nil)
	h.add("", baseWeek, nil)
	before := lstree(t, h.home)
	out, err := h.projectsText("--no-learn")
	if err != nil {
		t.Fatal(err)
	}
	flags := " --days 7 --end '2026-01-10' --root '" + h.root + "' --claude-dir '" + h.claude + "' --include-scratch --no-learn\n"
	want := `coach  2026-01-03 .. 2026-01-10  (7d)  2 project(s), most avoidable failures per session first

1. ` + h.project + `  4 session(s), 6 failed call(s), 3 avoidable, 1 to propose; 0.75 avoidable per session, not compared: 0 sessions last week (- from 0 sessions, - from 0 sessions the weeks before)
   R3 Read before editing (new)
   weekly-insights coach --project '` + h.project + `'` + flags + `
too few sessions read to rank (fewer than 3):

2. ` + h.work("notes") + `  1 session(s), 0 failed call(s), 0 avoidable, 0 to propose; - avoidable per session, not compared: 1 session this week (- from 0 sessions, - from 0 sessions the weeks before)
   nothing new to propose
   weekly-insights coach --project '` + h.work("notes") + `'` + flags + `
3 session(s) in no project: (no directory recorded) (1), ` + h.home + ` (1), ` + h.work("") + ` (1)

nothing was written: a project's command above saves its proposals for coach apply
`
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	rep, err := h.projectsJSON()
	if err != nil || fmt.Sprint(rep.Outside) != fmt.Sprintf("[{ 1} {%s 1} {%s 1}]", h.home, h.work("")) {
		t.Errorf("outside %v, %v", rep.Outside, err)
	}
	if lstree(t, h.home) != before {
		t.Error("coach --projects changed the home")
	}
}

// TestCoachProjectsDirectoryGone proposes nothing for a project whose
// directory is gone, not even the fix that was removed with it.
func TestCoachProjectsDirectoryGone(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 4)
	h.applyProjectAt()
	h.check(projectNow)
	top := func() (coach.ProjectRow, string) {
		t.Helper()
		rep, err := h.projectsJSON(afterEnd...)
		if err != nil || len(rep.Projects) != 1 {
			t.Fatalf("%+v, %v", rep, err)
		}
		out, err := h.projectsText(afterEnd...)
		if err != nil {
			t.Fatal(err)
		}
		return rep.Projects[0], out
	}
	if row, _ := top(); !row.Found || row.Top == nil || row.Top.Status != coach.StatusReapplySuggested {
		t.Fatalf("with the directory: %+v", row)
	}
	if err := os.RemoveAll(h.project); err != nil {
		t.Fatal(err)
	}
	row, out := top()
	if row.Found || row.Top != nil || row.Proposals != 0 || row.Avoidable != 12 {
		t.Errorf("without it: %+v", row)
	}
	if !strings.Contains(out, "0 to propose; 1.20 avoidable per session, not compared: 0 sessions last week (0.60, - from 0 sessions the weeks before)\n   directory not found, nothing proposed\n") || strings.Contains(out, "weekly-insights coach") {
		t.Errorf("output:\n%s", out)
	}
}

// TestCoachProjectsSymlinkedHome keeps a home recorded by its real path from
// swallowing the projects in it.
func TestCoachProjectsSymlinkedHome(t *testing.T) {
	h := newProjectHome(t)
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(h.home, link); err != nil {
		t.Fatal(err)
	}
	real := resolved(t, h.home)
	h.add(real, baseWeek, nil)
	h.add(filepath.Join(real, "work", "a"), baseWeek, nil)
	h.add(filepath.Join(real, ".claude"), baseWeek, nil)
	t.Setenv("HOME", link)
	rep, err := h.projectsJSON("--claude-dir", filepath.Join(link, ".claude"))
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Projects) != 1 || rep.Projects[0].Project != filepath.Join(real, "work", "a") || len(rep.Outside) != 2 {
		t.Errorf("projects %+v, outside %+v", rep.Projects, rep.Outside)
	}
}

func TestCoachProjectsEmpty(t *testing.T) {
	h := newProjectHome(t)
	out, err := h.projectsText()
	if err != nil || out != "no substantive sessions between 2026-01-03 and 2026-01-10 (0 excluded as scratch or eval)\n" {
		t.Errorf("%q, %v", out, err)
	}
	// A project with no substantive session has no row, and neither has a
	// directory outside every project.
	h.add(h.project, baseWeek, nil)
	h.add(h.home, baseWeek, nil)
	metas, _ := filepath.Glob(filepath.Join(h.root, "session-meta", "*.json"))
	for _, m := range metas {
		writeFile(t, m, strings.Replace(readFile(t, m), `"duration_minutes":30`, `"duration_minutes":0`, 1))
	}
	out, err = captureStdout(t, func() error { return cmdCoach(h.args("--projects", "--json")) })
	if err != nil || !strings.Contains(out, `"projects": []`) || !strings.Contains(out, `"outside": []`) {
		t.Errorf("%s, %v", out, err)
	}
}

// TestCoachProjectsPrintedCommand feeds the printed command for awkward
// directories to a shell and compares the arguments it gets.
func TestCoachProjectsPrintedCommand(t *testing.T) {
	for _, c := range []struct{ name, shell, dir, printed string }{
		{"space and quote", "sh", "it's a $(date) `x` \\ \"app\"", "it's a $(date) `x` \\ \"app\""},
		{"control characters", "bash", "a'\\\x1b[2J\n\u009b\xff b", `a'\\033[2J\012\302\233\377 b`},
	} {
		t.Run(c.name, func(t *testing.T) {
			sh, err := exec.LookPath(c.shell)
			if err != nil {
				t.Skip(err)
			}
			dir := "/work/" + c.dir
			rep := projectsReport{Projects: []coach.ProjectRow{{Project: dir, Found: true, Error: "open " + dir}}}
			rep.Window.Start = "2026-01-03T00:00:00Z"
			out := projectsText(rep, " --root "+coach.ShellQuote(dir))
			if !strings.Contains(out, "/work/"+c.printed+"  0 session(s)") || !strings.Contains(out, "error: open /work/"+c.printed+"\n") {
				t.Errorf("output:\n%s", out)
			}
			var line string
			for _, l := range strings.Split(out, "\n") {
				if strings.HasPrefix(l, "   weekly-insights ") {
					line = l
				}
			}
			got, err := exec.Command(sh, "-c", `weekly_insights() { printf '%s\0' "$@"; }; `+
				strings.Replace(line, "weekly-insights", "weekly_insights", 1)).Output()
			if err != nil {
				t.Fatalf("%s: %v", line, err)
			}
			if want := strings.Join([]string{"coach", "--project", dir, "--root", dir, ""}, "\x00"); string(got) != want {
				t.Errorf("%s gives %q, want %q", line, got, want)
			}
		})
	}
}

func TestCoachProjectsRefusals(t *testing.T) {
	h := newProjectHome(t)
	// Nothing may be read first, so a config that cannot be parsed is not
	// what the error is about.
	bad := filepath.Join(h.home, "bad.json")
	writeFile(t, bad, "{")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--project", h.project}, "--projects does not take --project: "},
		{[]string{"--project", ""}, "--projects does not take --project: "},
		{[]string{"--draft"}, "--projects does not take --draft: "},
		{[]string{"--dry-run"}, "--projects does not take --dry-run: "},
		{[]string{"--all"}, "--projects does not take --all: "},
	} {
		out, err := h.projectsText(append(c.args, "--config", bad)...)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) || out != "" {
			t.Errorf("%v: %v, output %q", c.args, err, out)
		}
	}
	if _, err := h.projectsText("--all=false", "--draft=false"); err != nil {
		t.Errorf("flags given as off: %v", err)
	}
}

// TestCoachProjectsOneBadProject keeps the other rows when one project's own
// files cannot be read, and fails outright when a file they share cannot.
func TestCoachProjectsOneBadProject(t *testing.T) {
	for _, c := range []struct {
		name string
		path func(h *projectHome, dir string) string
	}{
		{"CLAUDE.md", func(h *projectHome, dir string) string { return filepath.Join(dir, "CLAUDE.md") }},
		{"checks.jsonl", func(h *projectHome, dir string) string {
			return filepath.Join(h.reports(), "coach", "projects", coach.ProjectKey(dir), "checks.jsonl")
		}},
		{"proposals", func(h *projectHome, dir string) string {
			return filepath.Join(h.reports(), "coach", "projects", coach.ProjectKey(dir), "proposals-7d-2026-01-10.json")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, 3, 1)
			h.week(h.work("other"), baseWeek, 3, 3)
			if err := os.MkdirAll(h.work("other"), 0o700); err != nil {
				t.Fatal(err)
			}
			// A directory in the file's place cannot be read, as root too.
			if err := os.MkdirAll(c.path(h, h.work("other")), 0o700); err != nil {
				t.Fatal(err)
			}
			rep, err := h.projectsJSON()
			if err == nil || err.Error() != "1 project(s) could not be read; see their rows" {
				t.Errorf("err %v", err)
			}
			if len(rep.Projects) != 2 || rep.Projects[0].Error == "" || rep.Projects[0].Top != nil ||
				rep.Projects[0].Avoidable != 9 || len(rep.Projects[0].Trend.Windows) != 3 || rep.Projects[1].Error != "" || rep.Projects[1].Top == nil {
				t.Errorf("rows %+v", rep.Projects)
			}
			out, err := h.projectsText()
			if err == nil || !strings.Contains(out, "   error: "+rep.Projects[0].Error+"\n") {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}

	h := newProjectHome(t)
	h.week(h.project, baseWeek, 3, 1)
	if err := os.MkdirAll(filepath.Join(h.reports(), "coach"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(h.reports(), "coach", "applied.jsonl"), "{\n")
	out, err := h.projectsText()
	if err == nil || !strings.Contains(err.Error(), "applied.jsonl") || out != "" {
		t.Errorf("broken applied.jsonl: %v\n%s", err, out)
	}
}

// TestCoachProjectsExclusions says how many sessions the config dropped when
// it dropped them all.
func TestCoachProjectsExclusions(t *testing.T) {
	h := newProjectHome(t)
	h.add(h.project, baseWeek, nil)
	rep, err := coachProjectsRun(h.paths(), window.Options{End: projectApplied, Config: store.Config{ExcludeProjectGlobs: []string{h.home + "*"}}},
		func(o window.Options) (window.Result, error) { return window.Select(h.paths(), o) }, h.home, h.claude, h.reports(), true)
	if err != nil || !strings.HasSuffix(projectsText(rep, ""), "(1 excluded as scratch or eval)\n") {
		t.Errorf("%+v, %v", rep, err)
	}
}

// TestCoachProjectsCommandNeverEscapesQuoting pastes the command for a
// directory that tries to end the quoting. Every shell must read one word and
// run nothing else; bash also reads the exact path back.
func TestCoachProjectsCommandNeverEscapesQuoting(t *testing.T) {
	for _, dir := range []string{"/work/c\x01'; touch PWNED; #", "/work/c\n'; touch PWNED; #",
		"/work/c\x01'; touch PWNED; '", "/work/c\n'; touch PWNED; '", "/work/c\x01\\'; touch PWNED; '"} {
		line := `weekly_insights() { printf '%s\0' "$@"; }; weekly_insights ` + coach.ShellQuote(dir)
		for _, shell := range []string{"sh", "dash", "bash"} {
			sh, err := exec.LookPath(shell)
			if err != nil {
				continue
			}
			cmd := exec.Command(sh, "-c", line)
			cmd.Dir = t.TempDir()
			out, err := cmd.Output()
			if err != nil || strings.Count(string(out), "\x00") != 1 {
				t.Errorf("%s: %s gives %q, %v", shell, line, out, err)
			}
			if _, err := os.Lstat(filepath.Join(cmd.Dir, "PWNED")); err == nil {
				t.Errorf("%s: %s ran the directory name", shell, line)
			}
			if shell == "bash" && string(out) != dir+"\x00" {
				t.Errorf("bash reads %q, want %q", out, dir)
			}
		}
	}
}

// loseTranscripts deletes the transcripts of the sessions add made after the
// first from ones, and leaves their cached metadata.
func (h *projectHome) loseTranscripts(from, to int) {
	h.t.Helper()
	for n := from + 1; n <= to; n++ {
		if err := os.Remove(filepath.Join(h.claude, "projects", "-work", fmt.Sprintf("%08x-1111-4111-8111-111111111111.jsonl", n))); err != nil {
			h.t.Fatal(err)
		}
	}
}

// TestCoachProjectsLostTranscriptsThisWeek ranks by the sessions that could be
// read, and gives no rate when too few or none could.
func TestCoachProjectsLostTranscriptsThisWeek(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.work("steady"), baseWeek, 4, 2)
	from := h.sessions + 4
	h.week(h.work("some"), baseWeek, 10, 4)
	h.loseTranscripts(from, h.sessions)
	from = h.sessions
	h.week(h.work("none"), baseWeek, 5, 5)
	h.loseTranscripts(from, h.sessions)
	rep, err := h.projectsJSON()
	if err != nil || len(rep.Projects) != 3 {
		t.Fatalf("%+v, %v", rep, err)
	}
	// 12 failures over the 4 sessions read, not over all 10.
	some, steady, none := rep.Projects[0], rep.Projects[1], rep.Projects[2]
	if some.Project != h.work("some") || some.AvoidablePerSession != 3 || some.Sessions != 10 || some.Trend.Windows[2].SessionsRead != 4 {
		t.Errorf("some %+v", some)
	}
	if steady.Project != h.work("steady") || steady.AvoidablePerSession != 1.5 {
		t.Errorf("steady %+v", steady)
	}
	if none.Ranked || none.AvoidablePerSession != 0 || none.Trend.Windows[2].AvoidablePerSession != nil ||
		none.Trend.ChangeReason != "transcripts missing for 5 of 5 sessions this week" {
		t.Errorf("none %+v", none)
	}
	out, err := h.projectsText()
	if want := "; - avoidable per session, not compared: transcripts missing for 5 of 5 sessions this week ("; err != nil || !strings.Contains(out, want) {
		t.Errorf("%v, no %q in\n%s", err, want, out)
	}
}

// TestCoachProjectsReadsOnce counts the transcripts handed to the reader and
// deletes each after its first read, with the metadata gone after one load.
func TestCoachProjectsReadsOnce(t *testing.T) {
	h := newProjectHome(t)
	for _, name := range []string{"one", "two"} {
		for w := 0; w < 3; w++ {
			h.week(h.work(name), baseWeek.AddDate(0, 0, -7*w), 4, 1+w)
		}
	}
	want, err := h.projectsJSON()
	if err != nil {
		t.Fatal(err)
	}
	reads := map[string]int{}
	collect := collectFailures
	t.Cleanup(func() { collectFailures = collect })
	collectFailures = func(p store.Paths, ss []model.Session) ([]failures.Failure, int) {
		fails, read := collect(p, ss)
		for _, s := range ss {
			reads[s.Meta.SessionID]++
			if err := os.RemoveAll(p.TranscriptPath(s.Meta.SessionID)); err != nil {
				t.Error(err)
			}
		}
		return fails, read
	}
	once, selected := loadedOnce(h.paths()), 0
	sel := func(o window.Options) (window.Result, error) {
		r, err := once(o)
		if selected++; selected == 1 {
			err = errors.Join(err, os.RemoveAll(h.paths().SessionMeta()))
		}
		return r, err
	}
	o := window.Options{Days: 7, End: time.Date(2026, 1, 10, 23, 59, 59, 0, time.UTC), IncludeScratch: true}
	got, err := coachProjectsRun(h.paths(), o, sel, h.home, h.claude, h.reports(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Projects) != 2 || selected != 1+2*3 || len(reads) != h.sessions {
		t.Fatalf("%d projects, %d selections, %d of %d transcripts", len(got.Projects), selected, len(reads), h.sessions)
	}
	for id, n := range reads {
		if n != 1 {
			t.Errorf("%s was read %d times", id, n)
		}
	}
	for i := range got.Projects {
		if g, w := got.Projects[i].RateText(), want.Projects[i].Trend; g != "0.75 avoidable per session, lower (2.25, 1.50 the weeks before)" ||
			!reflect.DeepEqual(got.Projects[i].Trend.Windows, w.Windows) {
			t.Errorf("%s: %s, %+v, want %+v", got.Projects[i].Project, g, got.Projects[i].Trend.Windows, w.Windows)
		}
	}
}
