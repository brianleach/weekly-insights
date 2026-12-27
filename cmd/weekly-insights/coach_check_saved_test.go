package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
	"github.com/brianleach/weekly-insights/internal/window"
)

// fixHome has a project fix applied after a week of 6 failures, and a later
// week of 14 sessions, 11 to 24, the first four of them failing three times
// each. The later week is saved. It returns the fix's ID.
func fixHome(t *testing.T) (*projectHome, string) {
	t.Helper()
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	id := h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-24")
	return h, id
}

var columns = regexp.MustCompile(` {2,}`)

// afterCell is the AFTER column of a verdict as coach check prints it.
func afterCell(t *testing.T, v coach.Verdict) string {
	t.Helper()
	text, row, col := coach.CheckText([]coach.Verdict{v}), 1, 6
	if v.Yours {
		text, row, col = strings.TrimPrefix(coach.OwnChecksText([]coach.Verdict{v}), "\n"), 2, 5
	}
	cells := columns.Split(strings.Split(text, "\n")[row], -1)
	if len(cells) <= col {
		t.Fatalf("no AFTER column:\n%s", text)
	}
	return cells[col]
}

// wantVerdict checks the outcome, the reason and the AFTER column. A window
// with a word in place of its count shows no number.
func wantVerdict(t *testing.T, v coach.Verdict, outcome, reason, after string) {
	t.Helper()
	got := afterCell(t, v)
	if v.Outcome != outcome || v.Reason != reason || got != after {
		t.Errorf("%s (%s), AFTER %q\nwant %s (%s), AFTER %q", v.Outcome, v.Reason, got, outcome, reason, after)
	}
	cells := strings.Split(got, ",")
	for _, in := range v.Incomplete {
		i := slices.IndexFunc(v.After, func(w coach.WeekCount) bool { return w.Window == in.Window })
		if in.Gap != "" && (i >= len(cells) || cells[i] != in.Gap || strings.ContainsAny(cells[i], "0123456789")) {
			t.Errorf("AFTER %q, want %q for window %s", got, in.Gap, in.Window)
		}
		if in.Gap != "" && slices.Contains(v.Saved, in.Window) {
			t.Errorf("window %s is from the saved week and has the gap %q", in.Window, in.Gap)
		}
	}
}

// editCounts changes what a saved week holds for one path.
func (h *projectHome) editCounts(label, path string, edit func(c *snapshot.ProjectCounts)) {
	h.t.Helper()
	s := h.saved(label)
	c, ok := s.ByProject[path]
	if !ok {
		h.t.Fatalf("the week %s holds nothing for %s", label, path)
	}
	edit(&c)
	s.ByProject[path] = c
	if _, err := snapshot.Save(h.paths(), s); err != nil {
		h.t.Fatal(err)
	}
}

// TestProjectCheckReadsTheSavedWeek loses sessions of a judged week, or only
// their transcripts. Their count is in the saved week, or in none.
func TestProjectCheckReadsTheSavedWeek(t *testing.T) {
	const left = "10 of 14 transcripts read"
	for _, c := range []struct {
		name                   string
		from, to               int // the sessions lost
		metadata               bool
		older                  bool // saved by a version without the numbers of each project
		outcome, reason, after string
	}{
		{"nothing lost", 1, 0, false, false, coach.OutcomeRegressed, "6 to 12", "12"},
		{"the failing sessions", 11, 14, true, false, coach.OutcomeRegressed, "6 to 12, from the saved week", "12"},
		{"their transcripts", 11, 14, false, false, coach.OutcomeRegressed, "6 to 12, from the saved week", "12"},
		{"other sessions", 15, 18, true, false, coach.OutcomeRegressed, "6 to 12, from the saved week", "12"},
		{"the failing sessions, not saved", 11, 14, true, true, coach.OutcomeUnmeasurable, "window 2026-01-24: " + left, "not saved"},
		{"their transcripts, not saved", 11, 14, false, true, coach.OutcomeUnmeasurable, "window 2026-01-24: " + left, "not saved"},
		{"other sessions, not saved", 15, 18, true, true, coach.OutcomeRegressed, "6 to 12, " + left, "not saved"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, _ := fixHome(t)
			if c.older {
				h.without("2026-01-24", "by_project")
			}
			h.lose(c.from, c.to, c.metadata)
			v := h.checkScope(h.project, projectNow)
			t.Logf("coach check --project:\n%s", coach.CheckText([]coach.Verdict{v}))
			wantVerdict(t, v, c.outcome, c.reason, c.after)

			var saved []string
			if strings.HasSuffix(c.reason, ", from the saved week") {
				saved = []string{"2026-01-24"}
			}
			if !reflect.DeepEqual(v.Saved, saved) {
				t.Errorf("saved %q, want %q", v.Saved, saved)
			}
			line := strings.TrimSpace(readFile(t, h.projectChecks()))
			if got := strings.Contains(line, `"saved":["2026-01-24"]`); got != (saved != nil) {
				t.Errorf("saved in the line: %t\n%s", got, line)
			}
			if got := strings.Contains(line, `"expected":14,"gap":"not saved"}]`); got != (c.after == "not saved") {
				t.Errorf("gap in the line: %t\n%s", got, line)
			}
		})
	}
}

// TestNewFieldsAreOnlyAdded: a line with gap and saved has no other key than a
// version before them wrote, so that one reads it.
func TestNewFieldsAreOnlyAdded(t *testing.T) {
	h, _ := fixHome(t)
	h.week(h.project, afterWeek.AddDate(0, 0, 7), 14, 4) // 25 to 38, not saved
	h.lose(11, 14, true)
	h.lose(25, 28, false)
	v := h.checkScope(h.project, projectNow.AddDate(0, 0, 7))
	wantVerdict(t, v, coach.OutcomeUnmeasurable, "window 2026-01-31: 10 of 14 transcripts read", "12,not saved")

	var line map[string]json.RawMessage
	var incomplete []map[string]any
	if err := json.Unmarshal([]byte(readFile(t, h.projectChecks())), &line); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(line["incomplete"], &incomplete); err != nil || len(incomplete) != 1 {
		t.Fatalf("%v: %s", err, line["incomplete"])
	}
	before := []string{"checked_at", "id", "rule", "title", "applied_at", "weeks_observed", "present", "before", "after", "outcome", "reason", "project", "incomplete"}
	for k := range line {
		if k != "saved" && !slices.Contains(before, k) {
			t.Errorf("the line has %s", k)
		}
	}
	for k := range incomplete[0] {
		if k != "gap" && !slices.Contains([]string{"window", "of", "read", "expected"}, k) {
			t.Errorf("incomplete has %s", k)
		}
	}
	if string(line["saved"]) != `["2026-01-24"]` || incomplete[0]["gap"] != "not saved" {
		t.Errorf("saved %s, incomplete %v", line["saved"], incomplete)
	}
}

// TestNothingLostReadsNoSavedNumber: the saved week holds other numbers than
// the sessions on disk give. With nothing gone they are not used.
func TestNothingLostReadsNoSavedNumber(t *testing.T) {
	h, _ := fixHome(t)
	run := func() []string {
		t.Helper()
		vs := h.check(projectNow)
		j, err := marshalIndent(vs)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSpace(readFile(t, h.projectChecks())), "\n")
		return []string{coach.CheckText(vs), string(j), lines[len(lines)-1]}
	}
	before := run()
	h.editCounts("2026-01-24", h.project, func(c *snapshot.ProjectCounts) {
		c.Sessions, c.TranscriptsRead, c.Failed, c.Avoidable = 1, 0, 99, 99
		c.Known = map[string]int{"harness_rule/edit_before_read": 99}
		c.FacetSource, c.Friction = map[string]int{store.SourceBuiltin: 1}, map[string]int{taxonomy.FrictionUnverifiedClaim: 50}
	})
	after := run()
	for i, what := range []string{"text", "JSON", "appended line"} {
		if after[i] != before[i] {
			t.Errorf("%s changed:\n%s\nwas:\n%s", what, after[i], before[i])
		}
	}
	if !strings.Contains(before[0], "regressed  6 to 12\n") || strings.Contains(before[1], "saved") {
		t.Errorf("%s\n%s", before[0], before[1])
	}
}

// TestWeekFromBeforeProjectNumbers: a week of an older version still says how
// many sessions each project had, which shows a loss. It gives no count.
func TestWeekFromBeforeProjectNumbers(t *testing.T) {
	for _, fields := range [][]string{{"by_project"}, {"by_project", "sources"}} {
		h, _ := fixHome(t)
		h.without("2026-01-24", fields...)
		week := filepath.Join(h.root, "weekly", "2026-01-24.json")
		file := readFile(t, week)
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12", "12")
		if v.Incomplete != nil {
			t.Errorf("%v: %+v", fields, v.Incomplete)
		}
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
		if readFile(t, week) != file {
			t.Errorf("%v: the saved week changed", fields)
		}
	}
}

// TestGoneSessionsCountForTheFloor: 8 of 12 sessions are left. The week had 12,
// so the reason is what is gone, not that the week is too small.
func TestGoneSessionsCountForTheFloor(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 12, 4)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-24")
	h.without("2026-01-24", "by_project")
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 8 of 12 transcripts read", "not saved")
}

// TestWeekSavedWithTranscriptsUnread: transcripts were gone already when the
// week was saved, so its count is of the others only.
func TestWeekSavedWithTranscriptsUnread(t *testing.T) {
	for _, c := range []struct {
		name            string
		from, to        int // unread at the save
		outcome, reason string
		count           int // in the JSON: of the transcripts read at the save
	}{
		{"those of the failing sessions", 11, 14, coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", 0},
		{"those of other sessions", 21, 24, coach.OutcomeRegressed, "6 to 12, 10 of 14 transcripts read", 12},
		{"all", 11, 24, coach.OutcomeUnmeasurable, "window 2026-01-24: 0 of 14 transcripts read", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, 10, 2)
			h.week(h.project, afterWeek, 14, 4)
			h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
			h.lose(c.from, c.to, false)
			h.aggregate("2026-01-24")
			// Gone after the save: disk alone would say 8 or none of 14.
			h.loseMetadata(15, 16)
			if c.to < 15 || c.from > 16 {
				h.lose(15, 16, false)
			}
			v := h.checkScope(h.project, projectNow)
			wantVerdict(t, v, c.outcome, c.reason, "not known")
			if v.Saved != nil || len(v.After) != 1 || v.After[0].Count != c.count {
				t.Errorf("saved %q, after %+v", v.Saved, v.After)
			}
		})
	}
}

// TestProjectCheckSumsThePathsUnderIt: the failing sessions ran in a
// subdirectory. A directory whose name only starts alike is another project,
// and what that one lost is not this one's loss.
func TestProjectCheckSumsThePathsUnderIt(t *testing.T) {
	home := func(older ...string) *projectHome {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 6, 0)                       // 11 to 16
		h.week(filepath.Join(h.project, "web"), afterWeek, 8, 4) // 17 to 24
		h.week(h.project+"-other", afterWeek, 5, 2)              // 25 to 29
		h.week(h.work("other"), afterWeek, 5, 2)                 // 30 to 34
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		h.aggregate("2026-01-24")
		h.without("2026-01-24", older...)
		return h
	}
	for _, older := range [][]string{nil, {"by_project"}, {"by_project", "sources"}} {
		h := home(older...)
		h.lose(25, 34, true)
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12", "12")
		if v.Incomplete != nil || v.Saved != nil {
			t.Errorf("%v: the loss of another project counted: %+v", older, v)
		}
	}
	// The sessions of the others are still there and stand in for none.
	h := home()
	h.lose(17, 20, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
}

// TestNumbersOfAnOldPathAreNotRead: the sessions ran under another path. The
// project has none in the week, before and after those are gone.
func TestNumbersOfAnOldPathAreNotRead(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.work("old-app"), afterWeek, 14, 4)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-24")
	const none = "window 2026-01-24 has 0 substantive sessions, fewer than 10"
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, none, "0")
	h.lose(11, 14, true)
	v := h.checkScope(h.project, projectNow)
	wantVerdict(t, v, coach.OutcomeUnmeasurable, none, "0")
	if v.Incomplete != nil || v.Saved != nil {
		t.Errorf("%+v", v)
	}
}

// TestWeekSavedAtNoonStandsIn: the timer saved the week at the hour it ran,
// under the date the whole days of the window end on.
func TestWeekSavedAtNoonStandsIn(t *testing.T) {
	noon := time.Date(2026, 1, 24, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name                   string
		applied                time.Time
		outcome, reason, after string
	}{
		{"applied before it began", projectApplied, coach.OutcomeRegressed, "6 to 12, from the saved week", "12"},
		// The week began at noon of the 17th and the window at its midnight.
		{"applied that afternoon", time.Date(2026, 1, 17, 15, 0, 0, 0, time.UTC), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "mixed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, 10, 2)
			h.week(h.project, afterWeek, 14, 4)
			h.applyRule(coach.RuleHarness, c.applied, "--project", h.project)
			if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon, IncludeScratch: true}, false); err != nil {
				t.Fatal(err)
			}
			if s := h.saved("2026-01-24"); s.Window.Start != "2026-01-17T12:00:00Z" || s.ByProject[h.project].Sessions != 14 {
				t.Fatalf("%+v, %+v", s.Window, s.ByProject)
			}
			wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12", "12")
			h.lose(11, 14, true)
			wantVerdict(t, h.checkScope(h.project, projectNow), c.outcome, c.reason, c.after)
		})
	}
}

// trackFor tracks ownLine in the project's CLAUDE.md for a problem, from the
// 11th on.
func (h *projectHome) trackFor(opt coach.Options, problem string) {
	h.t.Helper()
	var out bytes.Buffer
	if err := trackLine(&out, flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, opt, ownLine, problem, "2026-01-11"); err != nil {
		h.t.Fatalf("%s%v", out.String(), err)
	}
}

// ownOne is the verdict on the one tracked line.
func (h *projectHome) ownOne(opt coach.Options) coach.Verdict {
	h.t.Helper()
	vs := h.own(opt)
	if len(vs) != 1 {
		h.t.Fatalf("verdicts %+v", vs)
	}
	return vs[0]
}

// lineHome has a line in the project's CLAUDE.md, a saved week of 10 sessions
// before it in which two fail three times each as f does, and a later one in
// which four do.
func lineHome(t *testing.T, f failure) (*projectHome, coach.Options) {
	t.Helper()
	h := newProjectHome(t)
	for _, w := range []struct {
		start time.Time
		bad   int
	}{{baseWeek, 2}, {afterWeek, 4}} {
		for i := range 10 {
			if i < w.bad {
				h.add(h.project, w.start, nil, f)
			} else {
				h.add(h.project, w.start, nil)
			}
		}
	}
	h.aggregate("2026-01-10", "2026-01-24")
	writeFile(t, filepath.Join(h.project, "CLAUDE.md"), "# Mine\n\n"+ownLine+"\n")
	return h, coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: projectNow, Project: h.project}
}

// TestTrackedProjectLine: a line of a project is judged as a fix is. What a
// saved week does not keep for a project has a word of its own.
func TestTrackedProjectLine(t *testing.T) {
	for problem, f := range map[string]failure{"edit_before_read": editBeforeRead, "no_such_file": missingPath} {
		t.Run(problem+", from the saved week", func(t *testing.T) {
			h, opt := lineHome(t, f)
			h.trackFor(opt, problem)
			h.lose(11, 14, true)
			v := h.ownOne(opt)
			// The week that ended the 17th is judged too. It had no sessions.
			wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12, from the saved week", "0,12")
			if !reflect.DeepEqual(v.Saved, []string{"2026-01-24"}) {
				t.Errorf("saved %q", v.Saved)
			}
		})
	}

	deniedLs := failure{"Bash", `{"command":"ls"}`, deniedStatus.text}
	for _, c := range []struct {
		name            string
		from, to        int
		outcome, reason string
	}{
		{"a denied command, the sessions with it gone", 11, 14, coach.OutcomeUnmeasurable, "window 2026-01-24: 6 of 10 transcripts read"},
		{"a denied command, other sessions gone", 15, 18, coach.OutcomeRegressed, "6 to 12, 6 of 10 transcripts read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, opt := lineHome(t, deniedLs)
			h.trackFor(opt, "denied:ls")
			wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, "6 to 12", "0,12")
			h.lose(c.from, c.to, true)
			wantVerdict(t, h.ownOne(opt), c.outcome, c.reason, "0,not kept")
		})
	}

	for _, c := range []struct {
		name            string
		corrected       int // sessions of the week before with the correction
		from            int // the first of the sessions gone, to 20
		outcome, reason string
	}{
		// With the correction in both sessions that are gone it is still 10 to 2.
		{"a correction that stands whatever is gone", 10, 19, coach.OutcomeStuck, "10 to 0, 8 of 10 sessions read"},
		{"a correction that may be in what is gone", 5, 17, coach.OutcomeUnmeasurable, "window 2026-01-24: 6 of 10 sessions read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, opt, _ := ownHome(t, false, 0)
			h.said(1, 20)
			h.corrections(1, c.corrected, "Use tabs.")
			if c.corrected < 10 {
				h.quiet(c.corrected+1, 10)
			}
			h.quiet(11, 20)
			h.trackFor(opt, "correction:Use tabs.")
			h.lose(c.from, 20, true)
			v := h.ownOne(opt)
			wantVerdict(t, v, c.outcome, c.reason, "0,not kept")
			// Facets cannot be made for a session that is gone.
			if got := ownCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, h.project, []coach.Verdict{v}, projectNow); got != "" {
				t.Errorf("commands: %s", got)
			}
		})
	}
}

// TestOtherWeeksShowALossAndGiveNoNumbers: a saved week of another length, or
// under another date, whose days overlap the window.
func TestOtherWeeksShowALossAndGiveNoNumbers(t *testing.T) {
	t.Run("only a week of 30 days", func(t *testing.T) {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 14, 4)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		end := time.Date(2026, 1, 24, 23, 59, 59, 0, time.UTC)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 30, End: end, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12", "12")
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
	})

	t.Run("a fix of 14 days beside weeks of 7", func(t *testing.T) {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, time.Date(2026, 1, 28, 10, 0, 0, 0, time.UTC), 14, 4)
		ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
		if len(ps) != 1 {
			t.Fatalf("proposals %+v", ps)
		}
		if _, err := coach.Apply(ps, coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Project: h.project,
			Label: "2026-01-10", Days: 14, Write: true, Now: projectApplied}); err != nil {
			t.Fatal(err)
		}
		h.aggregate("2026-01-31")
		now := time.Date(2026, 2, 8, 0, 0, 0, 0, time.UTC)
		wantVerdict(t, h.checkScope(h.project, now), coach.OutcomeRegressed, "6 to 12", "12")
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, now), coach.OutcomeUnmeasurable, "window 2026-02-07: 10 of 14 transcripts read", "not saved")
	})

	// What is gone from a week nobody saved leaves no trace.
	t.Run("no week saved", func(t *testing.T) {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 14, 4)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		h.lose(11, 14, true)
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeStuck, "6 to 0", "0")
		if v.Incomplete != nil {
			t.Errorf("%+v", v.Incomplete)
		}
	})

	t.Run("the week before lost sessions", func(t *testing.T) {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, openWeek, 5, 0)   // 11 to 15
		h.week(h.project, afterWeek, 14, 4) // 16 to 29
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		h.aggregate("2026-01-17", "2026-01-24")
		h.lose(11, 15, true)
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12", "12")
		if v.Incomplete != nil || v.Saved != nil {
			t.Errorf("%+v", v)
		}
	})
}

// TestSessionsStillOnDiskAreNotGone: the config leaves a directory out by now,
// which is no loss. A session that was too short to count never was one of the
// saved ones, so it stands in for none that is gone.
func TestSessionsStillOnDiskAreNotGone(t *testing.T) {
	for _, fields := range [][]string{nil, {"sources"}} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 14, 4)
		h.week(filepath.Join(h.project, "vendor"), afterWeek, 3, 0)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		h.aggregate("2026-01-24")
		h.without("2026-01-24", fields...)
		p := h.paths()
		vs, err := runCoachCheckProject(p, store.Config{ExcludeProjectGlobs: []string{"*/vendor"}}, loadedOnce(p), savedOnce(p), h.reports(), h.project, projectNow)
		if err != nil || len(vs) != 1 {
			t.Fatalf("%v: %+v, %v", fields, vs, err)
		}
		wantVerdict(t, vs[0], coach.OutcomeRegressed, "6 to 12", "12")
		if vs[0].Incomplete != nil || vs[0].Saved != nil {
			t.Errorf("%v: %+v", fields, vs[0])
		}
	}

	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 18, 4) // 11 to 28
	for n := 25; n <= 28; n++ {
		h.messages(n, 1)
	}
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-24")
	if c := h.saved("2026-01-24").ByProject[h.project]; c.Sessions != 14 {
		t.Fatalf("%+v", c)
	}
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
}

// frictionHome has a line of the project tracked for unverified claims: 3 in
// the 10 sessions of the week before, and in the later week 2 in each of the
// first bad of with sessions that have facets, beside without that have none.
func frictionHome(t *testing.T, before, with, without, bad int) (*projectHome, coach.Options) {
	t.Helper()
	h := newProjectHome(t)
	claims := func(n int) map[string]int { return map[string]int{taxonomy.FrictionUnverifiedClaim: n} }
	for i := range before {
		h.add(h.project, baseWeek, claims(min(1, max(0, 3-i))))
	}
	for i := range with {
		n := 0
		if i < bad {
			n = 2
		}
		h.add(h.project, afterWeek, claims(n))
	}
	h.week(h.project, afterWeek, without, 0)
	h.aggregate("2026-01-10", "2026-01-24")
	opt := coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Write: true, Now: projectNow, Project: h.project}
	writeFile(t, filepath.Join(h.project, "CLAUDE.md"), "# Mine\n\n"+ownLine+"\n")
	h.trackFor(opt, taxonomy.FrictionUnverifiedClaim)
	return h, opt
}

// TestFrictionRateFromTheSavedWeek: R2 is a rate over the sessions with facets,
// which a saved week holds for each project.
func TestFrictionRateFromTheSavedWeek(t *testing.T) {
	const regressed = "0.3/session to 0.57/session"
	h, opt := frictionHome(t, 10, 14, 0, 4)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, regressed, "0,0.57")
	// R2 reads no transcript, so one that is gone is nothing lost for it.
	h.lose(11, 14, false)
	h.editCounts("2026-01-24", h.project, func(c *snapshot.ProjectCounts) { c.Friction[taxonomy.FrictionUnverifiedClaim] = 99 })
	v := h.ownOne(opt)
	wantVerdict(t, v, coach.OutcomeRegressed, regressed, "0,0.57")
	if v.Incomplete != nil || v.Saved != nil {
		t.Errorf("%+v", v)
	}

	h, opt = frictionHome(t, 10, 14, 0, 4)
	h.loseMetadata(11, 14)
	h.lose(11, 14, false)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, regressed+", from the saved week", "0,0.57")
	h.editCounts("2026-01-24", h.project, func(c *snapshot.ProjectCounts) { c.FacetSource = map[string]int{store.SourceBuiltin: 14} })
	wantVerdict(t, h.ownOne(opt), coach.OutcomeUnmeasurable,
		fmt.Sprintf("facet source changed between 2026-01-10 (%s) and 2026-01-24 (%s), from the saved week", store.SourceCanonical, store.SourceBuiltin), "0,0.57")
}

// TestFacetsLeftOutAreNotSessionsGone: 12 of 15 facets speak for a busy week.
// With the 3 other sessions gone they do not.
func TestFacetsLeftOutAreNotSessionsGone(t *testing.T) {
	h, opt := frictionHome(t, 10, 12, 3, 0)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeStuck, "0.3/session to 0/session, 12 of 15 facets read", "0,0")
	h.lose(23, 25, true)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeStuck, "0.3/session to 0/session, 12 of 15 facets read, from the saved week", "0,0")
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.ownOne(opt), coach.OutcomeUnmeasurable, "window 2026-01-24: 12 of 15 sessions read", "0,not saved")
}

// TestWeekTheFixWasProposedFrom: its count is on the record. How many sessions
// it had is read from the saved week when some are gone.
func TestWeekTheFixWasProposedFrom(t *testing.T) {
	const gone = "window 2026-01-10: 4 of its %d sessions are gone, and no saved week holds the project's numbers for it"
	for _, c := range []struct {
		name            string
		sessions        int  // of that week
		unread          bool // two transcripts were gone when it was saved
		older           bool
		metadata        bool // sessions 3 to 6 are gone, not only their transcripts
		outcome, reason string
	}{
		{"saved", 10, false, false, true, coach.OutcomeRegressed, "6 to 12, from the saved week"},
		{"saved with transcripts unread", 10, true, false, true, coach.OutcomeRegressed, "6 to 12, from the saved week"},
		{"not saved", 10, false, true, true, coach.OutcomeUnmeasurable, fmt.Sprintf(gone, 10)},
		{"not saved, 10 left", 14, false, true, true, coach.OutcomeRegressed, "6 to 12"},
		{"only transcripts gone", 10, false, false, false, coach.OutcomeRegressed, "6 to 12"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newProjectHome(t)
			h.week(h.project, baseWeek, c.sessions, 2)
			h.week(h.project, afterWeek, 14, 4)
			h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
			if c.unread {
				h.lose(9, 10, false)
			}
			h.save("2026-01-10")
			if c.older {
				h.without("2026-01-10", "by_project")
			}
			h.lose(3, 6, c.metadata)
			// Its count is on the record, whatever a session did since.
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(h.transcript(1), later, later); err != nil {
				t.Fatal(err)
			}
			v := h.checkScope(h.project, projectNow)
			wantVerdict(t, v, c.outcome, c.reason, "12")
			var saved []string
			if strings.HasSuffix(c.reason, ", from the saved week") {
				saved = []string{"2026-01-10"}
			}
			if !reflect.DeepEqual(v.Saved, saved) {
				t.Errorf("saved %q, want %q", v.Saved, saved)
			}
		})
	}

	t.Run("the later week not saved", func(t *testing.T) {
		h, _ := fixHome(t)
		h.save("2026-01-10")
		h.without("2026-01-24", "by_project")
		h.lose(3, 6, true)
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
	})

	// A rate needs to know where the facets were from, with 10 sessions left too.
	h, opt := frictionHome(t, 14, 14, 0, 4)
	h.lose(11, 14, true)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, "0.21/session to 0.57/session, from the saved week", "0,0.57")
	h.without("2026-01-10", "by_project")
	wantVerdict(t, h.ownOne(opt), coach.OutcomeUnmeasurable, fmt.Sprintf(gone, 14), "0,0.57")
}

// TestCorrectionFixWithSessionsGone: a fix for a correction needs every facet of
// the week it was proposed from. Sessions that are gone have none to fill.
func TestCorrectionFixWithSessionsGone(t *testing.T) {
	// 12 sessions before the fix and 10, 13 to 22, after it.
	home := func(t *testing.T, filled bool) *projectHome {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 12, 0)
		h.week(h.project, afterWeek, 10, 0)
		h.said(1, 22)
		h.corrections(1, 3, "Use tabs.")
		h.quiet(4, 5)
		h.applyRule(coach.RuleCorrection, time.Date(2026, 1, 12, 9, 0, 0, 0, time.UTC), "--project", h.project)
		if filled {
			h.corrections(6, 9, "Use tabs.")
			h.quiet(10, 12)
		}
		h.corrections(13, 19, "Use tabs.")
		h.quiet(20, 22)
		h.save("2026-01-10")
		h.aggregate("2026-01-24")
		return h
	}
	commands := func(h *projectHome, v coach.Verdict) string {
		return facetCommands(flag.NewFlagSet("", flag.ContinueOnError), h.paths(), store.Config{}, h.project, []coach.Verdict{v}, projectNow)
	}

	h := home(t, true)
	h.lose(11, 12, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeHolding, "7 to 7, within the noise floor, from the saved week", "7")
	h.without("2026-01-10", "by_project")
	v := h.checkScope(h.project, projectNow)
	wantVerdict(t, v, coach.OutcomeUnmeasurable, "window 2026-01-10: 2 of its 12 sessions are gone, and no saved week holds the project's numbers for it", "7")
	if got := commands(h, v); got != "" {
		t.Errorf("commands: %s", got)
	}

	// The later week had 10 sessions, so the week before still needs its facets.
	h = home(t, false)
	h.lose(21, 22, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-10: 5 of 12 facets read", "not kept")
}

// TestShowAfterNamesTheSavedCount: coach show --after prints the count of the
// check beside what it finds on disk, and says that they differ.
func TestShowAfterNamesTheSavedCount(t *testing.T) {
	h, id := fixHome(t)
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	_, text := h.after(id, h.project, projectNow)
	for _, want := range []string{
		"verdict:  regressed, 6 to 12, from the saved week",
		"0 moments (10 of 14 sessions read); coach check counts 12\n   these do not agree: a file is gone or changed since the count",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}

	// The window is read once: a transcript that goes right after is not missed.
	collect := collectFailures
	t.Cleanup(func() { collectFailures = collect })
	collectFailures = func(p store.Paths, ss []model.Session) ([]failures.Failure, int) {
		fails, read := collect(p, ss)
		for _, s := range ss {
			if err := os.Remove(p.TranscriptPath(s.Meta.SessionID)); err != nil {
				t.Error(err)
			}
		}
		return fails, read
	}
	if _, text := h.after(id, h.project, projectNow); !strings.Contains(text, "transcripts read for 10 of 14 sessions\n") {
		t.Errorf("read again:\n%s", text)
	}
}

// TestSessionsAfterTheSavedHourAreCounted: the timer saved the week at noon, and
// sessions of the window began that afternoon. The saved week stands in for the
// sessions it counted, and those are counted as they are on disk.
func TestSessionsAfterTheSavedHourAreCounted(t *testing.T) {
	home := func(t *testing.T) *projectHome {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 10, 0)                                    // 11 to 20
		h.week(h.project, time.Date(2026, 1, 24, 15, 0, 0, 0, time.UTC), 4, 4) // 21 to 24
		h.week(h.project, afterWeek, 1, 0)                                     // 25, too short to count
		h.messages(25, 1)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		noon := time.Date(2026, 1, 24, 12, 0, 0, 0, time.UTC)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
		if c := h.saved("2026-01-24").ByProject[h.project]; c.Sessions != 10 || c.Failed != 0 {
			t.Fatalf("%+v", c)
		}
		// Written to after the save, as a session it did not count would be.
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(h.transcript(22), later, later); err != nil {
			t.Fatal(err)
		}
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12", "12")
		h.lose(11, 11, true)
		return h
	}
	h := home(t)
	v := h.checkScope(h.project, projectNow)
	wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	if v.Incomplete != nil {
		t.Errorf("%+v", v.Incomplete)
	}

	// The transcript of one of them is gone, and no saved week read it.
	h.lose(21, 21, false)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 13 of 14 transcripts read", "not known")

	// A week of 30 days counted them before one went whole. The week saved at
	// noon never held it. Each week saw another session go, which makes two,
	// and a session too short to count that both name makes them no fewer.
	h = home(t)
	month(t, h)
	h.lose(21, 21, true)
	h.lose(25, 25, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 12 of 14 transcripts read", "not saved")
}

// TestWeeksTheTimerSavedOneAfterAnother: each week ends at the hour the timer
// ran, so the next one covers the last hours of the judged week before it. A
// session that is gone is read in the week that counted it, and takes no
// numbers from the week before.
func TestWeeksTheTimerSavedOneAfterAnother(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)                                     // 11 to 24
	h.week(h.project, time.Date(2026, 1, 27, 10, 0, 0, 0, time.UTC), 14, 2) // 25 to 38
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	for _, day := range []int{24, 31} {
		noon := time.Date(2026, 1, day, 12, 0, 0, 0, time.UTC)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	wantVerdict(t, h.checkScope(h.project, now), coach.OutcomeHolding, "6 to 6, within the noise floor", "12,6")
	h.lose(11, 11, true)
	h.lose(25, 25, true)
	v := h.checkScope(h.project, now)
	wantVerdict(t, v, coach.OutcomeHolding, "6 to 6, within the noise floor, from the saved week", "12,6")
	if !reflect.DeepEqual(v.Saved, []string{"2026-01-24", "2026-01-31"}) {
		t.Errorf("saved %q", v.Saved)
	}
	// Only the later week lost a session: the one before is counted from disk.
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	h.week(h.project, time.Date(2026, 1, 27, 10, 0, 0, 0, time.UTC), 14, 2)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	for _, day := range []int{24, 31} {
		noon := time.Date(2026, 1, day, 12, 0, 0, 0, time.UTC)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	h.lose(25, 25, true)
	v = h.checkScope(h.project, now)
	wantVerdict(t, v, coach.OutcomeHolding, "6 to 6, within the noise floor, from the saved week", "12,6")
	if !reflect.DeepEqual(v.Saved, []string{"2026-01-31"}) {
		t.Errorf("saved %q", v.Saved)
	}
}

// TestWeekThatEndsWhereTheJudgedWeekBegins: it covers no day of the judged
// week, so what is gone from it is not gone from that.
func TestWeekThatEndsWhereTheJudgedWeekBegins(t *testing.T) {
	for _, named := range []bool{false, true} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, openWeek, 5, 0)   // 11 to 15
		h.week(h.project, afterWeek, 14, 4) // 16 to 29
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		end := time.Date(2026, 1, 17, 23, 59, 59, 0, time.UTC)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 14, End: end, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
		h.aggregate("2026-01-24")
		if named {
			// The 30 days saw the two sessions go. The 14 days place them
			// before the judged week began.
			month(t, h)
		} else {
			h.without("2026-01-17-14d", "sources")
		}
		h.lose(11, 12, true)
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12", "12")
		if v.Incomplete != nil || v.Saved != nil {
			t.Errorf("named %t: %+v", named, v)
		}
	}
}

// TestWeeksSavedADayApart: both weeks name the sessions that are gone. They
// are of the judged week all the same, whose own saved week names them.
func TestWeeksSavedADayApart(t *testing.T) {
	h, _ := fixHome(t)
	h.aggregate("2026-01-23")
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	// Four sessions are gone, and not four for each week that saw them go.
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
}

// TestWeekSavedADayOffIsTheOnlyWitness: no judged week reads the week saved a
// day off, so the sessions it names are not of another week.
func TestWeekSavedADayOffIsTheOnlyWitness(t *testing.T) {
	const left = "window 2026-01-24: 10 of 14 transcripts read"
	last := time.Date(2026, 1, 24, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		off string
		at  time.Time // the sessions of the judged week
	}{{"2026-01-23", afterWeek}, {"2026-01-25", afterWeek}, {"2026-01-30", last}} {
		off := c.off
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, c.at, 14, 4)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		h.aggregate(off)
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, left, "not saved")
		// The judged week is first saved now, after the loss.
		h.aggregate("2026-01-24")
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, left, "not saved")
	}
}

// TestTimerRanAtAnotherHour: the week saved at 15:00 and the next one, saved at
// 9:00, both name a session of the hours between. It is of the earlier week,
// and going does not put it in the later one.
func TestTimerRanAtAnotherHour(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 0)                                     // 11 to 20
	h.week(h.project, time.Date(2026, 1, 24, 10, 0, 0, 0, time.UTC), 1, 1)  // 21
	h.week(h.project, time.Date(2026, 1, 27, 10, 0, 0, 0, time.UTC), 10, 0) // 22 to 31
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	for _, end := range []time.Time{time.Date(2026, 1, 24, 15, 0, 0, 0, time.UTC), time.Date(2026, 1, 31, 9, 0, 0, 0, time.UTC)} {
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: end, IncludeScratch: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	wantVerdict(t, h.checkScope(h.project, now), coach.OutcomeStuck, "6 to 0", "3,0")
	h.lose(21, 21, true)
	// The reason is of the later week, which is counted from disk.
	v := h.checkScope(h.project, now)
	wantVerdict(t, v, coach.OutcomeStuck, "6 to 0", "3,0")
	if !reflect.DeepEqual(v.Saved, []string{"2026-01-24"}) {
		t.Errorf("saved %q", v.Saved)
	}
}

// TestWeekWithoutNamesSawTheSameLoss: a saved week that does not name its
// sessions may have lost the ones another week names.
func TestWeekWithoutNamesSawTheSameLoss(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	end := time.Date(2026, 1, 21, 23, 59, 59, 0, time.UTC)
	if _, _, err := weekAggregate(h.paths(), window.Options{Days: 14, End: end, IncludeScratch: true}, false); err != nil {
		t.Fatal(err)
	}
	h.without("2026-01-21-14d", "sources")
	h.aggregate("2026-01-24")
	month(t, h)
	h.without("2026-01-24-30d", "sources")
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
}

// TestTwoWeeksSawDifferentSessionsGo: the earlier week lost one session of the
// project and names two that are gone, one of them of another project. The
// later week lost two.
func TestTwoWeeksSawDifferentSessionsGo(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 0)      // 11 to 20
	h.week(h.work("other"), afterWeek, 1, 0) // 21
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	end := time.Date(2026, 1, 21, 23, 59, 59, 0, time.UTC)
	if _, _, err := weekAggregate(h.paths(), window.Options{Days: 14, End: end, IncludeScratch: true}, false); err != nil {
		t.Fatal(err)
	}
	h.week(h.project, afterWeek, 4, 4) // 22 to 25
	h.aggregate("2026-01-24")
	h.lose(11, 11, true)
	h.lose(21, 22, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 12 of 14 transcripts read", "not saved")
}

// month saves the 30 days that end with the 24th.
func month(t *testing.T, h *projectHome) {
	t.Helper()
	monthTo(t, h, 24)
}

// monthTo saves the 30 days that end with a day of January.
func monthTo(t *testing.T, h *projectHome, day int) {
	t.Helper()
	end := time.Date(2026, 1, day, 23, 59, 59, 0, time.UTC)
	if _, _, err := weekAggregate(h.paths(), window.Options{Days: 30, End: end, IncludeScratch: true}, false); err != nil {
		t.Fatal(err)
	}
}

// TestWeekSavedAfterTheLossGivesNoNumbers: another saved week shows that
// sessions are gone. A week saved after they went does not hold them.
func TestWeekSavedAfterTheLossGivesNoNumbers(t *testing.T) {
	const left = "window 2026-01-24: 10 of 14 transcripts read"
	// The 30 days end with the judged week, or a week after it.
	for _, c := range []struct {
		older bool
		day   int
	}{{false, 24}, {true, 24}, {false, 31}} {
		older := c.older
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 14, 4)
		h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
		monthTo(t, h, c.day)
		if older {
			h.without("2026-01-24-30d", "by_project", "sources")
		}
		h.lose(11, 14, true)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, left, "not saved")
		h.aggregate("2026-01-24")
		if c := h.saved("2026-01-24").ByProject[h.project]; c.Sessions != 10 || c.Failed != 0 {
			t.Fatalf("%+v", c)
		}
		v := h.checkScope(h.project, projectNow)
		wantVerdict(t, v, coach.OutcomeUnmeasurable, left, "not saved")
		if v.Saved != nil {
			t.Errorf("older %t: saved %q", older, v.Saved)
		}
	}

	// Sessions of other days are gone too. Their own week holds them, so they
	// are not of this window, and its week saw all that is gone from it.
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, openWeek, 5, 0)   // 11 to 15
	h.week(h.project, afterWeek, 14, 4) // 16 to 29
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-17", "2026-01-24")
	month(t, h)
	h.lose(11, 12, true)
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(h.transcript(20), later, later); err != nil {
		t.Fatal(err)
	}
	// Nothing of the judged week is gone, so it is counted from disk.
	v := h.checkScope(h.project, projectNow)
	wantVerdict(t, v, coach.OutcomeRegressed, "6 to 12", "12")
	if v.Incomplete != nil || v.Saved != nil {
		t.Errorf("%+v", v)
	}
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(h.transcript(20), earlier, earlier); err != nil {
		t.Fatal(err)
	}
	h.lose(16, 19, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, left, "not saved")
}

// TestWeekThatDoesNotNameItsSessions: without `sources` nothing says which of
// the sessions on disk are in the numbers of the saved week.
func TestWeekThatDoesNotNameItsSessions(t *testing.T) {
	for _, metadata := range []bool{true, false} {
		h, _ := fixHome(t)
		h.without("2026-01-24", "sources")
		h.lose(11, 14, metadata)
		wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
	}
}

// TestSessionsOfAnotherProjectGone: a saved week names its sessions and not
// their projects. A session of another project that went before the week was
// saved is not one that the week failed to count for this project.
func TestSessionsOfAnotherProjectGone(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 0)      // 11 to 20
	h.week(h.work("other"), afterWeek, 2, 0) // 21 and 22
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	month(t, h)
	h.week(h.project, afterWeek, 4, 4) // 23 to 26
	h.lose(21, 21, true)
	h.aggregate("2026-01-24")
	h.lose(22, 23, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	// One session of the project is gone, of the two that the week names.
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 13 of 14 transcripts read", "not saved")
}

// TestShortSessionGone: a session too short to count has no numbers that a
// saved week could lack.
func TestShortSessionGone(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 15, 4) // 11 to 25
	h.messages(25, 1)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	month(t, h)
	h.lose(25, 25, true)
	h.aggregate("2026-01-24")
	h.lose(11, 11, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	h.without("2026-01-24", "by_project")
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 13 of 14 transcripts read", "not saved")
}

// TestFilesOnDiskHoldMoreThanTheSavedWeek: a session ran on after the week was
// saved. No verdict is from a saved count that the files left contradict.
func TestFilesOnDiskHoldMoreThanTheSavedWeek(t *testing.T) {
	h, _ := fixHome(t)
	var lines []string
	for i := range 12 {
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":%q,"input":%s}]}}`, i, editBeforeRead.tool, editBeforeRead.input),
			fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":%q}]}}`, i, editBeforeRead.text))
	}
	writeFile(t, h.transcript(15), strings.Join(lines, "\n")+"\n")
	// The time of the file does not show it.
	earlier := time.Now().Add(-time.Hour)
	if err := os.Chtimes(h.transcript(15), earlier, earlier); err != nil {
		t.Fatal(err)
	}
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 24", "24")
	h.lose(11, 13, true)
	// 3 and 12 on disk, where the saved week counted 12 in all.
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 15, 11 of 14 transcripts read", "not saved")

	// A transcript written to after the save, whatever it holds by now.
	h, _ = fixHome(t)
	h.lose(11, 11, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, from the saved week", "12")
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(h.transcript(15), later, later); err != nil {
		t.Fatal(err)
	}
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 9, 13 of 14 transcripts read", "not saved")
}

// TestFacetsMadeAfterTheSave: a rate from the saved week would leave out the
// facets a session on disk got since.
func TestFacetsMadeAfterTheSave(t *testing.T) {
	h, opt := frictionHome(t, 10, 12, 2, 4) // 11 to 22 with facets, 23 and 24 without
	h.loseMetadata(11, 14)
	h.lose(11, 14, false)
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, "0.3/session to 0.67/session, 12 of 14 facets read, from the saved week", "0,0.67")
	// A session the week did not count is counted as it is, facets and all.
	h.add(h.project, afterWeek, map[string]int{taxonomy.FrictionUnverifiedClaim: 5})
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, "0.3/session to 1/session, 13 of 15 facets read, from the saved week", "0,1")
	h.facets(23, map[string]any{"friction_counts": map[string]int{taxonomy.FrictionUnverifiedClaim: 5}})
	wantVerdict(t, h.ownOne(opt), coach.OutcomeRegressed, "0.3/session to 1/session, 10 of 15 sessions read", "0,not saved")
}

// TestShowAfterHasTheWordOfTheCheck: where the check has a word in place of a
// count, coach show --after prints the word, and counts the sessions gone.
func TestShowAfterHasTheWordOfTheCheck(t *testing.T) {
	h, id := fixHome(t)
	h.without("2026-01-24", "by_project")
	h.lose(11, 14, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeUnmeasurable, "window 2026-01-24: 10 of 14 transcripts read", "not saved")
	_, text := h.after(id, h.project, projectNow)
	if !strings.Contains(text, "   transcripts read for 10 of 14 sessions\n   0 moments (10 of 14 sessions read); coach check has no count: not saved\n") ||
		strings.Contains(text, "coach check counts") || strings.Contains(text, "these do not agree") {
		t.Errorf("not saved:\n%s", text)
	}

	// The week began at noon of the 17th, before the fix of that afternoon.
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	id = h.applyRule(coach.RuleHarness, time.Date(2026, 1, 17, 15, 0, 0, 0, time.UTC), "--project", h.project)
	noon := time.Date(2026, 1, 24, 12, 0, 0, 0, time.UTC)
	if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: noon, IncludeScratch: true}, false); err != nil {
		t.Fatal(err)
	}
	h.lose(11, 14, true)
	if _, text := h.after(id, h.project, projectNow); !strings.Contains(text, "0 moments (10 of 14 sessions read); coach check has no count: mixed\n") {
		t.Errorf("mixed:\n%s", text)
	}

	// The saved week read 12 calls in the transcripts it had, and 9 are left.
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	id = h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.lose(21, 24, false)
	h.aggregate("2026-01-24")
	h.lose(11, 11, true)
	wantVerdict(t, h.checkScope(h.project, projectNow), coach.OutcomeRegressed, "6 to 12, 10 of 14 transcripts read", "not known")
	if _, text := h.after(id, h.project, projectNow); !strings.Contains(text, "; coach check has no count: not known\n") || strings.Contains(text, "these do not agree") {
		t.Errorf("not known:\n%s", text)
	}
}

// TestProjectCheckReadsEachFileOnce: one run lists the saved weeks once, for the
// fixes and the lines of a project together, and reads no transcript twice for
// either. coach track reads no saved week for its count.
func TestProjectCheckReadsEachFileOnce(t *testing.T) {
	h, opt, _ := ownHome(t, false, 4)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	lists, reads := 0, map[string]int{}
	list, collect := listSaved, collectFailures
	t.Cleanup(func() { listSaved, collectFailures = list, collect })
	listSaved = func(p store.Paths) ([]snapshot.Snapshot, error) {
		lists++
		return list(p)
	}
	collectFailures = func(p store.Paths, ss []model.Session) ([]failures.Failure, int) {
		for _, s := range ss {
			reads[s.Meta.SessionID]++
		}
		return collect(p, ss)
	}
	h.trackFor(opt, "edit_before_read")
	if lists != 0 {
		t.Errorf("coach track listed the saved weeks %d times", lists)
	}
	h.lose(11, 14, true)
	clear(reads)

	// On the real clock, so every week since is judged: only the one that ended
	// the 24th has the 12 failed edits, and only in the saved week.
	out, err := h.checkCmd("--project", h.project)
	if err != nil || !strings.Contains(out, "  12,0,") || !strings.Contains(out, "  0,12,0,") {
		t.Fatalf("%s%v", out, err)
	}
	if lists != 1 {
		t.Errorf("the saved weeks were listed %d times", lists)
	}
	// The fixes and the lines are counted apart, each from its own windows.
	for id, n := range reads {
		if n > 2 {
			t.Errorf("the transcript of %s was read %d times", id, n)
		}
	}
	if len(reads) == 0 {
		t.Error("no transcript was read")
	}
}

// TestWeekPageShowsTheSavedWeek: week judges every project as coach check
// --project does, lists the saved weeks once for all of them, and writes the
// files it wrote before.
func TestWeekPageShowsTheSavedWeek(t *testing.T) {
	w := newWeekProjects(t)
	w.fix("alpha", 0)        // sessions 1 to 20
	beta := w.fix("beta", 5) // 21 to 40, the failing ones 31 to 35
	if _, _, err := w.run(); err != nil {
		t.Fatal(err)
	}
	// The next run is for other days, as a week later: the saved week stays.
	next := w.base.AddDate(0, 0, 13).Format("2006-01-02")
	names := func() map[string]bool {
		out := map[string]bool{}
		for name := range tree(t, w.home) {
			out[strings.ReplaceAll(strings.ReplaceAll(name, next, "DAY"), w.end(), "DAY")] = true
		}
		return out
	}
	before := names()
	lists := 0
	list := listSaved
	t.Cleanup(func() { listSaved = list })
	listSaved = func(p store.Paths) ([]snapshot.Snapshot, error) {
		lists++
		return list(p)
	}

	w.lose(31, 35, true)
	for _, c := range []struct{ after, outcome, reason string }{
		{"15", coach.OutcomeRegressed, "6 to 15, from the saved week"},
		{"not saved", coach.OutcomeUnmeasurable, "window " + w.end() + ": 5 of 10 transcripts read"},
	} {
		lists = 0
		_, dir, err := w.run("--end", next)
		if err != nil {
			t.Fatal(err)
		}
		if lists != 1 {
			t.Errorf("the saved weeks were listed %d times", lists)
		}
		out, err := w.checkCmd("--project", beta, "--json")
		var vs []coach.Verdict
		if err != nil || json.Unmarshal([]byte(out), &vs) != nil || len(vs) != 1 {
			t.Fatalf("coach check: %s%v", out, err)
		}
		wantVerdict(t, vs[0], c.outcome, c.reason, c.after)
		row := "<td>6</td><td>" + c.after + "</td><td class=\"verdict\">" + c.outcome + "</td><td>" + c.reason + "</td>"
		page := readFile(t, filepath.Join(dir, "projects.html"))
		if !strings.Contains(page, row) {
			t.Errorf("no %s on the page:\n%s", row, page)
		}
		// On a phone the reason wraps inside its cell and is not cut off.
		if !strings.Contains(page, "@media(max-width:600px){td:last-child{overflow-wrap:anywhere}}") {
			t.Error("the last cell of a row does not wrap on a phone")
		}
		for name := range names() {
			if !before[name] {
				t.Errorf("a new file: %s", name)
			}
		}
		if c.outcome == coach.OutcomeRegressed {
			w.without(w.end(), "by_project")
		}
	}
}
