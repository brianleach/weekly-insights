package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
)

const ownLine = "- Read the file first."

// ownHome has a line in the global CLAUDE.md or in that of the project, a saved
// week of 6 failed edits before it and one of bad times 3 after it.
func ownHome(t *testing.T, global bool, bad int) (h *projectHome, opt coach.Options, md string) {
	t.Helper()
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, bad)
	h.aggregate("2026-01-10", "2026-01-24")
	opt = coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: projectNow}
	md = filepath.Join(h.claude, "CLAUDE.md")
	if !global {
		opt.Project, md = h.project, filepath.Join(h.project, "CLAUDE.md")
	}
	writeFile(t, md, "# Mine\n\n"+ownLine+"\n")
	return h, opt, md
}

func (h *projectHome) track(opt coach.Options, since string) (string, error) {
	h.t.Helper()
	var out bytes.Buffer
	err := trackLine(&out, flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt, ownLine, "edit_before_read", since)
	return out.String(), err
}

func (h *projectHome) own(opt coach.Options) []coach.Verdict {
	h.t.Helper()
	vs, err := runOwnCheck(h.paths(), store.Config{}, h.reports(), h.claude, opt.Project, opt.Now)
	if err != nil {
		h.t.Fatal(err)
	}
	return vs
}

// TestTrackedLineIsJudged: a line is tracked, judged by the weeks after it,
// edited, tracked again and untracked, and CLAUDE.md never changes.
func TestTrackedLineIsJudged(t *testing.T) {
	for _, global := range []bool{true, false} {
		for bad, want := range map[int]string{0: coach.OutcomeStuck, 2: coach.OutcomeHolding, 5: coach.OutcomeRegressed} {
			t.Run(map[bool]string{true: "global ", false: "project "}[global]+want, func(t *testing.T) {
				h, opt, md := ownHome(t, global, bad)
				var scope []string
				if !global {
					scope = []string{"--project", h.project}
				}
				before := tree(t, h.home)
				dry := opt
				dry.Write = false
				out, err := h.track(dry, "2026-01-11")
				if err != nil || !strings.Contains(out, "the week that ended 2026-01-10, 6 failed calls") || !strings.Contains(out, "dry run") {
					t.Fatalf("%s%v", out, err)
				}
				if !reflect.DeepEqual(tree(t, h.home), before) {
					t.Error("the dry run wrote something")
				}
				if _, err := h.track(opt, "2026-01-11"); err != nil {
					t.Fatal(err)
				}
				after := tree(t, h.home)
				file := filepath.Join(h.reports(), "coach", "tracked.jsonl")
				if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != 0o600 {
					t.Fatalf("%v, %v", fi, err)
				}
				for path := range after {
					if _, was := before[path]; !was && !strings.HasPrefix(file, filepath.Join(h.home, path)) && !strings.HasPrefix(file, path) {
						t.Errorf("wrote %s", path)
					}
				}
				toCheck := "\nunchecked, for a verdict: weekly-insights coach check"
				if !global {
					toCheck += " --project " + coach.ShellQuote(h.project)
				}
				if hist, err := h.history(scope...); err != nil || !strings.Contains(hist, toCheck+"\n") {
					t.Errorf("history before a check: %s%v", hist, err)
				}
				vs := h.own(opt)
				// A project's empty week between the two counts as one too.
				weeks := map[bool]int{true: 1, false: 2}[global]
				if len(vs) != 1 || vs[0].Outcome != want || vs[0].Weeks != weeks || !vs[0].Yours || vs[0].Project != opt.Project {
					t.Fatalf("%+v", vs)
				}
				id := vs[0].ID
				hist, err := h.history(scope...)
				if err != nil || strings.Contains(hist, toCheck) || !strings.Contains(hist, "yours: ") || !strings.Contains(hist, want+", 6 to ") || !strings.Contains(hist, ownLine) {
					t.Errorf("history: %s%v", hist, err)
				}
				var data struct {
					Fixes []coach.FixHistory `json:"fixes"`
					Yours []coach.OwnLine    `json:"yours"`
				}
				js, err := h.history(append([]string{"--json"}, scope...)...)
				if err != nil || json.Unmarshal([]byte(js), &data) != nil || len(data.Fixes) != 0 || len(data.Yours) != 1 || data.Yours[0].ID != id {
					t.Errorf("history --json: %s%v", js, err)
				}

				writeFile(t, md, "# Mine\n\n- Read the whole file first.\n")
				text, err := h.checkCmd(scope...)
				again := "coach track --line 'THE LINE NOW' --for 'edit_before_read'"
				stop := "coach untrack " + id
				if !global {
					again += " --project " + coach.ShellQuote(h.project)
					stop += " --project " + coach.ShellQuote(h.project)
				}
				if err != nil || !strings.Contains(text, "  not found  ") || !strings.Contains(text, again) || !strings.Contains(text, stop+"\n") {
					t.Errorf("check after an edit: %s%v", text, err)
				}
				if js, err := h.checkCmd(append([]string{"--json"}, scope...)...); err != nil || !strings.Contains(js, `"not_found"`) || !strings.Contains(js, `"yours": true`) {
					t.Errorf("check --json: %s%v", js, err)
				}

				untrack := func(args ...string) error {
					return cmdCoachUntrack(&bytes.Buffer{}, append(append([]string{id}, scope...), args...))
				}
				if err := untrack(); err != nil || len(h.own(opt)) != 1 {
					t.Errorf("a dry run of untrack: %v", err)
				}
				if err := untrack("--project", ""); err == nil || err.Error() != "--project needs a directory" {
					t.Errorf("untrack with an empty --project: %v", err)
				}
				if err := untrack("--write"); err != nil || len(h.own(opt)) != 0 {
					t.Errorf("untrack: %v", err)
				}
				if got := readFile(t, md); got != "# Mine\n\n- Read the whole file first.\n" {
					t.Errorf("CLAUDE.md is now %q", got)
				}
			})
		}
	}
}

// TestTrackBaseline: the baseline is the last saved week before the line, or
// there is none and nothing is recorded.
func TestTrackBaseline(t *testing.T) {
	for _, c := range []struct {
		name, since string
		prepare     func(*projectHome)
		want        string // in the output, or in the error with refused
		refused     bool
	}{
		{"the day after a week", "2026-01-11", nil, "ended 2026-01-10, 6 failed calls", false},
		{"weeks later", "2026-01-24", nil, "ended 2026-01-10, 6 failed calls", false},
		{"after the second week", "2026-01-25", nil, "ended 2026-01-24, 15 failed calls", false},
		{"no day given", "", nil, "since no --since says when", false},
		{"the day a week ended", "2026-01-10", nil, "no saved week ended before 2026-01-10", true},
		{"before any week", "2025-12-01", nil, "no saved week ended before 2025-12-01", true},
		{"tomorrow", "2026-01-26", nil, "is after today", true},
		{"no day", "last week", nil, "is not a day as YYYY-MM-DD", true},
		{"a lost transcript", "2026-01-11", func(h *projectHome) { h.lose(3, 3, false) }, "9 of 10 transcripts read", true},
		{"a clean week", "2026-01-25", func(h *projectHome) {
			for n := 11; n <= 15; n++ {
				writeFile(h.t, h.transcript(n), "{}\n")
			}
		}, "never be stuck", false},
	} {
		for _, global := range []bool{true, false} {
			h, opt, _ := ownHome(t, global, 5)
			if c.prepare != nil {
				c.prepare(h)
			}
			out, err := h.track(opt, c.since)
			_, statErr := os.Stat(filepath.Join(h.reports(), "coach", "tracked.jsonl"))
			if c.refused {
				if err == nil || !strings.Contains(err.Error(), c.want) || statErr == nil {
					t.Errorf("%s, global %t: %v, %v", c.name, global, err, statErr)
				}
			} else if err != nil || !strings.Contains(out, c.want) || statErr != nil {
				t.Errorf("%s, global %t: %s%v, %v", c.name, global, out, err, statErr)
			}
		}
	}
}

// TestTrackProjectBaseline: a project's line is counted from the project's own
// sessions, whatever the saved week holds.
func TestTrackProjectBaseline(t *testing.T) {
	h, opt, _ := ownHome(t, false, 5)
	h.week(filepath.Join(h.home, "work", "other"), baseWeek, 10, 3)
	h.aggregate("2026-01-10")
	if out, err := h.track(opt, "2026-01-11"); err != nil || !strings.Contains(out, "ended 2026-01-10, 6 failed calls") {
		t.Errorf("%s%v", out, err)
	}
	h, opt, _ = ownHome(t, true, 5)
	h.week(filepath.Join(h.home, "work", "other"), baseWeek, 10, 3)
	h.aggregate("2026-01-10")
	if out, err := h.track(opt, "2026-01-11"); err != nil || !strings.Contains(out, "ended 2026-01-10, 15 failed calls") {
		t.Errorf("global: %s%v", out, err)
	}
}

// TestTrackCommand runs the command itself, on the real clock.
func TestTrackCommand(t *testing.T) {
	h, _, _ := ownHome(t, true, 5)
	cfg := filepath.Join(h.home, "config.json")
	writeFile(t, cfg, `{"exclude_project_globs":[]}`)
	track := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := cmdCoachTrack(&out, append([]string{"--root", h.root, "--config", cfg}, args...))
		return out.String(), err
	}
	full := []string{"--line", ownLine, "--for", "edit_before_read", "--since", "2026-01-11"}
	if out, err := track("--list"); err != nil || out != coach.ProblemsText() {
		t.Errorf("--list: %s%v", out, err)
	}
	for want, args := range map[string][]string{
		"usage: ":                         {"--line", ownLine},
		"coach track --list names":        {"--for", "edit_before_read"},
		"takes one of these":              {"--line", ownLine, "--for", "being slow"},
		"unexpected argument \"extra\"":   append(full[:len(full):len(full)], "extra"),
		"--project needs a directory":     append(full[:len(full):len(full)], "--project", ""),
		"the Claude config directory: it": append(full[:len(full):len(full)], "--project", h.claude),
	} {
		if _, err := track(args...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", args, err)
		}
	}
	if out, err := track(full...); err != nil || !strings.Contains(out, "dry run") {
		t.Errorf("a dry run: %s%v", out, err)
	}
	next := "weekly-insights coach check --config " + coach.ShellQuote(cfg) + " --root " + coach.ShellQuote(h.root) + "\n"
	if out, err := track(append(full, "--write")...); err != nil || !strings.Contains(out, "tracked: recorded") || !strings.Contains(out, next) {
		t.Errorf("--write: %s%v", out, err)
	}
	writeFile(t, filepath.Join(h.project, "CLAUDE.md"), ownLine+"\n")
	if out, err := track(append(full, "--project", h.project, "--write")...); err != nil || !strings.Contains(out, "coach check --project "+coach.ShellQuote(h.project)+" --config ") {
		t.Errorf("--write in a project: %s%v", out, err)
	}
	recs, err := coach.TrackedRecords(h.reports(), "")
	if err != nil || len(recs) != 1 {
		t.Fatalf("%+v, %v", recs, err)
	}
	if err := cmdCoachUntrack(&bytes.Buffer{}, []string{recs[0].ID, "--write"}); err != nil {
		t.Fatal(err)
	}
	if hist, err := h.history(); err != nil || !strings.Contains(hist, "  unchecked  ") || strings.Contains(hist, "for a verdict") {
		t.Errorf("history of an untracked line: %s%v", hist, err)
	}
	if err := cmdCoachUntrack(&bytes.Buffer{}, nil); err == nil || err.Error() != untrackUsage {
		t.Errorf("untrack without an ID: %v", err)
	}
}

// TestTrackCorrectionNeedsEveryFacet: a correction is refused, and later not
// judged, until each session of the week has facets, and both times the command
// that fills them is printed.
func TestTrackCorrectionNeedsEveryFacet(t *testing.T) {
	for _, global := range []bool{true, false} {
		h, opt, _ := ownHome(t, global, 0)
		cfg := filepath.Join(h.home, "config.json")
		writeFile(t, cfg, `{"exclude_project_globs":[]}`)
		files := " --config " + coach.ShellQuote(cfg) + " --root " + coach.ShellQuote(h.root)
		var scope []string
		if !global {
			scope = []string{"--project", h.project}
		}
		fill := func(week, files string) string {
			window := " --days 7 --end '" + week + "'" + files
			if !global {
				return "to fill them: weekly-insights extract --all" + window
			}
			return "to fill them: weekly-insights extract --all" + window + " && weekly-insights aggregate --quiet" + window
		}
		facets := func(from, to int, quote string) {
			for n := from; n <= to; n++ {
				h.facets(n, map[string]any{"user_corrections": []string{quote}})
			}
		}
		track := func() (string, error) {
			var out bytes.Buffer
			err := cmdCoachTrack(&out, append([]string{"--root", h.root, "--config", cfg, "--line", ownLine, "--for", "correction:Use tabs.",
				"--since", "2026-01-11", "--write"}, scope...))
			return out.String(), err
		}
		refused := func(missing string) {
			t.Helper()
			if _, err := track(); err == nil || !strings.Contains(err.Error(), missing+" of 10 sessions have no facets") || !strings.HasSuffix(err.Error(), fill("2026-01-10", files)) {
				t.Errorf("global %t: %v", global, err)
			}
			if _, err := os.Stat(filepath.Join(h.reports(), "coach", "tracked.jsonl")); err == nil {
				t.Errorf("global %t: a refusal was recorded", global)
			}
		}
		facets(1, 4, "Use tabs.")
		facets(5, 5, "Stop.")
		h.aggregate("2026-01-10")
		refused("5")
		facets(6, 10, "Stop.")
		if global {
			refused("5") // the saved week does not have them yet
		}
		h.aggregate("2026-01-10")
		if out, err := track(); err != nil || !strings.Contains(out, "ended 2026-01-10, 4 sessions") {
			t.Fatalf("global %t: %s%v", global, out, err)
		}

		facets(11, 15, "Stop.")
		h.aggregate("2026-01-24")
		check := func() (coach.Verdict, string) {
			vs := h.own(opt)
			return vs[0], ownCommands(flag.NewFlagSet("", flag.ContinueOnError), opt.Project, vs)
		}
		if v, next := check(); v.Outcome != coach.OutcomeUnmeasurable || v.Reason != "window 2026-01-24: 5 of 10 facets read" ||
			next != "unmeasurable, facets are missing; "+fill("2026-01-24", "")+"\n" {
			t.Errorf("global %t: %+v\n%s", global, v, next)
		}
		facets(16, 20, "Stop.")
		h.aggregate("2026-01-24")
		if v, next := check(); v.Outcome != coach.OutcomeStuck || v.Reason != "4 to 0" || next != "" {
			t.Errorf("global %t: %+v\n%s", global, v, next)
		}
	}
}

// TestTrackedLinesMoveNothing: the proposals, their order, the history of the
// fixes, the input of a draft and the week's pages are the same with and
// without tracked lines that regressed.
func TestTrackedLinesMoveNothing(t *testing.T) {
	w := newWeekProjects(t)
	dir := w.fix("demo-app", 5)
	h, first := w.projectHome, w.base.Format("2006-01-02")
	// What a draft is made for, in the last week: friction and failures that no
	// rule covers. The week before has facets too, so the two can be compared.
	for i, at := range []time.Time{w.base.AddDate(0, 0, -2), w.base.AddDate(0, 0, 11), w.base.AddDate(0, 0, 11), w.base.AddDate(0, 0, 11)} {
		h.add(filepath.Join(h.home, "work", "other"), at.Add(10*time.Hour), nil, failure{"mcp__notes__search", `{}`, "the server did not answer"})
		h.facets(h.sessions, map[string]any{"session_id": sessionID(h.sessions), "underlying_goal": "fix", "goal_categories": map[string]int{"bug_fixing": 1},
			"outcome": "fully_achieved", "user_satisfaction_counts": map[string]int{"satisfied": 1}, "claude_helpfulness": "very_helpful",
			"session_type": "single_task", "friction_counts": map[string]int{"wrong_approach": 2 * i}, "primary_success": "none", "brief_summary": "fixed"})
	}
	h.aggregate(first)
	ps := byRule(h.coach("--end", first), coach.RuleHarness)
	if _, err := coach.Apply(ps, w.options("", first)); err != nil || len(ps) != 1 {
		t.Fatalf("%+v, %v", ps, err)
	}
	mds := map[string]string{"": filepath.Join(h.claude, "CLAUDE.md"), dir: filepath.Join(dir, "CLAUDE.md")}
	for _, md := range mds {
		writeFile(t, md, readFile(t, md)+"\n"+ownLine+"\n")
	}
	outputs := func() map[string]string {
		out := map[string]string{}
		_, bundle, err := w.run()
		if err != nil {
			t.Fatal(err)
		}
		for _, page := range []string{"coach.html", "projects.html", "trend.html", "index.html"} {
			out[page] = readFile(t, filepath.Join(bundle, page))
		}
		for name, scope := range map[string][]string{"global": nil, "project": {"--project", dir}} {
			b, err := json.Marshal(h.coach(append(scope, "--end", w.end())...))
			if err != nil {
				t.Fatal(err)
			}
			out["coach "+name] = regexp.MustCompile(`"checked_at":"[^"]*"`).ReplaceAllString(string(b), "")
			hist, err := h.history(scope...)
			if err != nil {
				t.Fatal(err)
			}
			out["history "+name], _, _ = strings.Cut(hist, "\nyours: ")
		}
		if out["draft"], err = captureStdout(t, func() error {
			return cmdCoach(h.args("--end", w.end(), "--draft", "--dry-run"))
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	outputs() // the first run has no verdicts to rank by yet
	without := outputs()
	if !strings.Contains(without["history global"], ps[0].ID) {
		t.Fatalf("the fixture has no fix:\n%s", without["history global"])
	}
	if d := without["draft"]; !strings.Contains(d, "\nGap: friction:wrong_approach\n") || !strings.Contains(d, "\nGap: failure:mcp_error:notes\n") {
		t.Fatalf("the draft has no gaps:\n%s", d)
	}
	judged := func() {
		for project := range mds {
			vs := h.own(coach.Options{Project: project, Now: time.Now().UTC()})
			if len(vs) != 1 || vs[0].Outcome != coach.OutcomeRegressed {
				t.Fatalf("%+v", vs)
			}
		}
	}
	for project := range mds {
		opt := coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: time.Now().UTC(), Project: project}
		if _, err := h.track(opt, w.base.AddDate(0, 0, 1).Format("2006-01-02")); err != nil {
			t.Fatal(err)
		}
	}
	judged()
	checks := filepath.Join(h.reports(), "coach", "tracked-checks.jsonl")
	saved := readFile(t, checks)
	for name, got := range outputs() {
		if got != without[name] {
			t.Errorf("%s differs:\n%s\n---\n%s", name, without[name], got)
		}
		if strings.Contains(got, "Read the file first") {
			t.Errorf("%s holds the line", name)
		}
	}
	if readFile(t, checks) != saved {
		t.Error("week judged the tracked lines")
	}
}
