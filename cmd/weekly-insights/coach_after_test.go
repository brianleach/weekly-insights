package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// applyRule applies the one proposal of rule for the window ending 2026-01-10.
func (h *projectHome) applyRule(rule string, at time.Time, scope ...string) string {
	h.t.Helper()
	ps := byRule(h.coach(scope...), rule)
	if len(ps) != 1 {
		h.t.Fatalf("%s proposals: %+v", rule, ps)
	}
	h.applyOne(ps[0], at)
	return ps[0].ID
}

func (h *projectHome) applyOne(p coach.Proposal, at time.Time) {
	h.t.Helper()
	if _, err := coach.Apply([]coach.Proposal{p}, coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Project: p.Project,
		Label: "2026-01-10", Days: 7, Write: true, Now: at}); err != nil {
		h.t.Fatal(err)
	}
}

// aggregate saves the snapshot of each week.
func (h *projectHome) aggregate(labels ...string) {
	h.t.Helper()
	for _, l := range labels {
		end, _ := time.Parse("2006-01-02", l)
		if _, _, err := weekAggregate(h.paths(), window.Options{Days: 7, End: end.Add(24*time.Hour - time.Second), IncludeScratch: true}, false); err != nil {
			h.t.Fatal(err)
		}
	}
}

// after is showAfter and its text, with nothing excluded.
func (h *projectHome) after(id, project string, now time.Time) (coach.After, string) {
	h.t.Helper()
	a, err := showAfter(h.paths(), store.Config{}, h.reports(), h.claude, project, id, now)
	if err != nil {
		h.t.Fatal(err)
	}
	return a, coach.AfterText(a)
}

func (h *projectHome) checkScope(project string, now time.Time) coach.Verdict {
	h.t.Helper()
	var vs []coach.Verdict
	var err error
	if project != "" {
		vs = h.check(now)
	} else if vs, err = runCoachCheck(h.paths(), store.Config{}, h.reports(), h.claude, now); err != nil {
		h.t.Fatal(err)
	}
	if len(vs) != 1 {
		h.t.Fatalf("verdicts %+v", vs)
	}
	return vs[0]
}

func kinds(a coach.After) []coach.GroupKind {
	var out []coach.GroupKind
	for _, g := range a.Groups {
		out = append(out, g.Kind)
	}
	return out
}

// failedAt adds a session in the project that begins at start and fails the
// same way at each time.
func (h *projectHome) failedAt(start time.Time, times ...time.Time) {
	h.t.Helper()
	h.add(h.project, start, nil)
	var lines []string
	for i, at := range times {
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t%d","name":"Edit","input":{"file_path":"/work/%s.go"}}]}}`, i, at.Format("0102T1504")),
			fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":[{"type":"tool_result","tool_use_id":"t%d","is_error":true,"content":%q}]}}`, at.Format(time.RFC3339), i, editBeforeRead.text))
	}
	writeFile(h.t, h.transcript(h.sessions), strings.Join(lines, "\n")+"\n")
}

// TestShowAfterAgreesWithCheck compares the judged window with the verdict for
// each outcome. The week open at the apply is shown and not judged.
func TestShowAfterAgreesWithCheck(t *testing.T) {
	for _, global := range []bool{true, false} {
		for bad, outcome := range map[int]string{4: coach.OutcomeRegressed, 2: coach.OutcomeHolding, 0: coach.OutcomeStuck} {
			t.Run(fmt.Sprintf("global %t %s", global, outcome), func(t *testing.T) {
				h := newProjectHome(t)
				h.week(h.project, baseWeek, 10, 2)
				h.week(h.project, openWeek, 10, 3)
				h.week(h.project, afterWeek, 10, bad)
				project, scope := h.project, []string{"--project", h.project}
				if global {
					project, scope = "", nil
					h.aggregate("2026-01-10", "2026-01-17", "2026-01-24")
				}
				id := h.applyRule(coach.RuleHarness, projectApplied, scope...)
				v := h.checkScope(project, projectNow)
				if v.Outcome != outcome || len(v.After) != 1 || v.After[0].Count != 3*bad {
					t.Fatalf("verdict %+v", v)
				}
				before := lstree(t, h.home)
				a, text := h.after(id, project, projectNow)
				if lstree(t, h.home) != before {
					t.Error("show --after wrote something")
				}
				if !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupBetween, coach.GroupJudged, coach.GroupOpen}) {
					t.Fatalf("groups\n%s", text)
				}
				if g := a.Groups[1]; *g.Count != v.After[0] || len(g.Moments) != 3*bad || g.Read != 10 || g.Sessions != 10 {
					t.Errorf("judged window %+v, verdict %+v", g, v.After)
				}
				if len(a.Groups[0].Moments) != 9 || !a.Present || a.Verdict == nil {
					t.Errorf("%+v", a)
				}
				for _, want := range []string{"\n   in place: yes\n", "\n   verdict:  " + outcome + ", 6 to ",
					"\n== 2026-01-17 23:59 UTC .. 2026-01-24 23:59 UTC, judged by coach check\n   transcripts read for 10 of 10 sessions\n" +
						fmt.Sprintf("   %d moments; coach check counts %d\n", 3*bad, 3*bad)} {
					if !strings.Contains(text, want) {
						t.Errorf("lacks %q:\n%s", want, text)
					}
				}
				if strings.Contains(text, "do not agree") || strings.Contains(text, "counted") {
					t.Errorf("a disagreement:\n%s", text)
				}
			})
		}
	}
}

// TestShowAfterCorrectionsAndFriction does the same for the rules that count
// sessions, where the global count is the saved snapshot's.
func TestShowAfterCorrectionsAndFriction(t *testing.T) {
	const quote = "Use make, not go build."
	for _, global := range []bool{true, false} {
		h := newProjectHome(t)
		project, scope := h.project, []string{"--project", h.project}
		week := func(at time.Time, repeats, claims int) {
			for i := 0; i < 10; i++ {
				q := fmt.Sprintf("Something else, %d.", h.sessions)
				if i < repeats {
					q = quote
				}
				h.corrected(at, q, q)
				n := map[string]int{}
				if i < claims {
					n["unverified_claim"] = 1
				}
				h.facets(h.sessions, map[string]any{"user_corrections": []string{q}, "friction_counts": n})
			}
		}
		week(baseWeek.AddDate(0, 0, -14), 0, 1)
		week(baseWeek.AddDate(0, 0, -7), 0, 2)
		week(baseWeek, 2, 3)
		week(afterWeek, 5, 6)
		week(afterWeek.AddDate(0, 0, 5), 1, 1)
		if global {
			project, scope = "", nil
			h.aggregate("2025-12-27", "2026-01-03", "2026-01-10", "2026-01-24")
		}
		now := projectNow.AddDate(0, 0, 2)
		id := map[string]string{}
		for _, p := range h.coach(scope...).Proposals {
			id[p.Rule] = p.ID
		}
		h.applyRule(coach.RuleFriction, projectApplied, scope...)
		if v := h.checkScope(project, now); v.Outcome != coach.OutcomeRegressed || v.After[0].Rate != 0.6 {
			t.Fatalf("R2 %+v", v)
		}
		a, text := h.after(id[coach.RuleFriction], project, now)
		for _, want := range []string{"\nfriction is counted per session, so this lists sessions, not moments\n",
			"\n   facets found for 10 of 10 sessions\n   6 sessions, their facets count unverified_claim 6 times: 0.6 a session with facets; coach check counts 0.6\n",
			"not judged yet\n   facets found for 10 of 10 sessions\n   1 session, their facets count unverified_claim 1 time: 0.1 a session with facets\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("R2, global %t, lacks %q:\n%s", global, want, text)
			}
		}
		if len(a.Groups[0].Repeats) != 6 || strings.Contains(text, "do not agree") {
			t.Errorf("R2, global %t:\n%s", global, text)
		}

		if err := os.Remove(filepath.Join(h.reports(), "coach", "applied.jsonl")); err != nil {
			t.Fatal(err)
		}
		h.applyRule(coach.RuleCorrection, projectApplied, scope...)
		if v := h.checkScope(project, now); v.Outcome != coach.OutcomeRegressed || v.After[0].Count != 5 {
			t.Fatalf("R1 %+v", v)
		}
		a, text = h.after(id[coach.RuleCorrection], project, now)
		if len(a.Groups[0].Repeats) != 5 || !strings.Contains(text, "\n   transcripts read for 10 of 10 sessions\n   facets found for 10 of 10 sessions\n   the correction is shown in 5 sessions; coach check counts 5\n") ||
			!strings.Contains(text, "\n   the correction is shown in 1 session\n") || strings.Count(text, "      "+quote+"\n") != 6 ||
			strings.Contains(text, "Something else") || strings.Contains(text, "do not agree") {
			t.Errorf("R1, global %t:\n%s", global, text)
		}
		if !global {
			continue
		}
		// The snapshot still counts sessions of which nothing is left.
		for lost := 31; lost <= 34; lost++ {
			for _, f := range []string{h.transcript(lost), filepath.Join(h.root, "session-meta", sessionID(lost)+".json")} {
				if err := os.Remove(f); err != nil {
					t.Fatal(err)
				}
			}
		}
		_, text = h.after(id[coach.RuleCorrection], project, now)
		// The quotes come from a map, whose order may be the sorted one by luck.
		for range 100 {
			if _, again := h.after(id[coach.RuleCorrection], project, now); again != text {
				t.Fatalf("not the same twice:\n%s\n%s", text, again)
			}
		}
		if !strings.Contains(text, "transcripts read for 6 of 10 sessions\n") || !strings.Contains(text, "shown in 1 session (6 of 10 sessions read); coach check counts 5\n   these do not agree") ||
			!strings.Contains(text, "\nno transcript left to read for 4 of 10 sessions: 0000001f, 00000020, 00000021, 00000022\n") {
			t.Errorf("R1 with lost sessions:\n%s", text)
		}
	}
}

// TestShowAfterStartsAtTheApply has failures an hour on either side of the
// apply, in sessions of their own and in one that ran on past it.
func TestShowAfterStartsAtTheApply(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	at, hour := projectApplied, time.Hour
	h.failedAt(at.Add(-hour), at.Add(-hour))
	h.failedAt(at.Add(hour), at.Add(hour))
	h.failedAt(at.Add(-2*hour), at.Add(-90*time.Minute), at.Add(90*time.Minute))
	open := time.Date(2026, 1, 25, 8, 0, 0, 0, time.UTC)
	h.failedAt(open, open)
	quiet := h.sessions + 1
	h.failedAt(at.Add(-3*hour), at.Add(2*hour))
	if err := os.Chtimes(h.transcript(quiet), at.Add(-hour), at.Add(-hour)); err != nil {
		t.Fatal(err)
	}
	id := h.applyRule(coach.RuleHarness, at, "--project", h.project)
	a, text := h.after(id, h.project, open.Add(hour))
	want := map[coach.GroupKind]string{coach.GroupRanOn: "/work/0111T1030.go", coach.GroupBetween: "/work/0111T1000.go", coach.GroupOpen: "/work/0125T0800.go"}
	if !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupRanOn, coach.GroupBetween, coach.GroupJudged, coach.GroupOpen}) {
		t.Fatalf("groups\n%s", text)
	}
	for _, g := range a.Groups {
		var got []string
		for _, m := range g.Moments {
			got = append(got, m.Subject)
		}
		if strings.Join(got, " ") != want[g.Kind] {
			t.Errorf("group %d has %v, want %s", g.Kind, got, want[g.Kind])
		}
	}
	// No session began in the judged window: that is no count of zero.
	if !strings.Contains(text, "judged by coach check\n   cannot be shown: no session of these days is on record\n   coach check counts 0 here\n") {
		t.Errorf("the empty window:\n%s", text)
	}
	// Three days after the apply there is something to show already.
	if a, _ := h.after(id, h.project, at.AddDate(0, 0, 3)); !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupRanOn, coach.GroupOpen}) || len(a.Groups[1].Moments) != 1 || a.Verdict != nil {
		t.Errorf("after three days: %+v", a)
	}
}

// TestShowAfterFrictionChangedSinceTheSnapshot takes the facets of two sessions
// away and adds two sessions, one of them without facets.
func TestShowAfterFrictionChangedSinceTheSnapshot(t *testing.T) {
	h := newProjectHome(t)
	for w, claims := range []int{1, 2, 3, 6} {
		at := baseWeek.AddDate(0, 0, []int{-14, -7, 0, 12}[w])
		for i := 0; i < 10; i++ {
			n := map[string]int{}
			if i < claims {
				n["unverified_claim"] = 1
			}
			h.add(h.project, at, n)
		}
	}
	h.aggregate("2025-12-27", "2026-01-03", "2026-01-10", "2026-01-24")
	id := h.applyRule(coach.RuleFriction, projectApplied)
	for _, n := range []int{31, 32} {
		if err := os.Remove(filepath.Join(h.root, "weekly-facets", sessionID(n)+".json")); err != nil {
			t.Fatal(err)
		}
	}
	// A correction after the apply does not date the friction of its session.
	h.facets(21, map[string]any{"user_corrections": []string{"Use tabs."}, "friction_counts": map[string]int{"unverified_claim": 1}})
	writeFile(t, h.transcript(21), `{"type":"user","timestamp":"2026-01-12T10:00:00Z","message":{"content":"Use tabs."}}`+"\n")
	h.add(h.project, afterWeek, nil)
	h.add(h.project, afterWeek, map[string]int{})
	// On the 20th the window that ends on the 24th leaves no days to come.
	a, text := h.after(id, "", afterWeek)
	if !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupJudged}) || !strings.Contains(text, "\n   facets found for 9 of 12 sessions\n"+
		"   4 sessions, their facets count unverified_claim 4 times: 0.44 a session with facets (9 of 12 sessions have facets); coach check counts 0.6\n   these do not agree") {
		t.Errorf("%s", text)
	}
}

// TestShowAfterLeavesOutOtherSessions has the same failure in another project
// and in an excluded directory, before, between, in and after the windows.
func TestShowAfterLeavesOutOtherSessions(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	id := h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	mine := h.project
	for _, dir := range []string{h.work("other"), filepath.Join(mine, "vendor")} {
		h.project = dir
		h.failedAt(projectApplied.Add(-time.Hour), projectApplied.Add(time.Hour))
		for _, at := range []time.Time{openWeek, afterWeek, projectNow} {
			h.failedAt(at, at)
		}
	}
	h.project = mine
	a, err := showAfter(h.paths(), store.Config{ExcludeProjectGlobs: []string{"*/vendor"}}, h.reports(), h.claude, mine, id, projectNow.Add(time.Hour))
	if err != nil || !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupJudged, coach.GroupOpen}) || a.Groups[0].Sessions+a.Groups[1].Sessions != 0 {
		t.Errorf("%v\n%s", err, coach.AfterText(a))
	}
}

// TestShowAfterCountsASessionOnce begins one session at each end of the judged
// window, which has both.
func TestShowAfterCountsASessionOnce(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	id := h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	end := projectNow.Add(-time.Second)
	h.failedAt(end, end)
	h.failedAt(end.AddDate(0, 0, -7), end)
	a, text := h.after(id, h.project, projectNow.Add(time.Hour))
	if !slices.Equal(kinds(a), []coach.GroupKind{coach.GroupJudged, coach.GroupOpen}) || len(a.Groups[0].Moments) != 2 || a.Groups[1].Sessions != 0 {
		t.Errorf("%s", text)
	}
}

func TestShowAfterCorrectionInASessionThatRanOn(t *testing.T) {
	h := newProjectHome(t)
	h.corrected(baseWeek, "Use tabs.", "Use tabs.")
	h.corrected(baseWeek, "Use tabs.", "Use tabs.")
	entry := func(at time.Time) string {
		return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"content":"Use tabs."}}`, at.Format(time.RFC3339))
	}
	writeFile(t, h.transcript(1), entry(projectApplied.Add(-time.Hour))+"\n"+entry(projectApplied.Add(time.Hour))+"\n")
	id := h.applyRule(coach.RuleCorrection, projectApplied, "--project", h.project)
	a, text := h.after(id, h.project, projectApplied.Add(2*time.Hour))
	if g := a.Groups[0]; g.Kind != coach.GroupRanOn || len(g.Repeats) != 1 || len(g.Repeats[0].Turns) != 1 || !g.Repeats[0].Turns[0].At.After(projectApplied) ||
		strings.Contains(text, "more than one turn") {
		t.Errorf("%s", text)
	}
}

// TestShowAfterCountsFromTheLatestApply reverts and applies again: the first
// apply's days and its verdict are left out.
func TestShowAfterCountsFromTheLatestApply(t *testing.T) {
	for _, scope := range [][]string{nil, {"--project"}} {
		h := newProjectHome(t)
		project := ""
		if scope != nil {
			project, scope = h.project, append(scope, h.project)
		}
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 10, 4)
		h.week(h.project, afterWeek.AddDate(0, 0, 7), 10, 1)
		h.aggregate("2026-01-10", "2026-01-24", "2026-01-31")
		p := byRule(h.coach(scope...), coach.RuleHarness)[0]
		id := p.ID
		h.applyOne(p, projectApplied)
		h.checkScope(project, projectNow)
		opt := coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(), Project: project, Write: true, Now: projectNow}
		if _, err := coach.Revert(id, opt); err != nil {
			t.Fatal(err)
		}
		if _, err := showAfter(h.paths(), store.Config{}, h.reports(), h.claude, project, id, projectNow); err == nil || !strings.Contains(err.Error(), id+" was reverted on 2026-01-25") {
			t.Errorf("reverted: %v", err)
		}
		h.applyOne(p, projectNow.AddDate(0, 0, 1))
		a, text := h.after(id, project, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
		n := 0
		for _, g := range a.Groups {
			n += len(g.Moments)
		}
		if n != 3 || a.Verdict != nil || !strings.Contains(text, "verdict:  none since it was applied") {
			t.Errorf("project %q: %d moments\n%s", project, n, text)
		}
	}
}

// TestShowAfterLostWindow deletes the judged window's transcripts, then its
// metadata too.
func TestShowAfterLostWindow(t *testing.T) {
	for _, global := range []bool{true, false} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 10, 4)
		project, scope := h.project, []string{"--project", h.project}
		if global {
			project, scope = "", nil
			h.aggregate("2026-01-10", "2026-01-24")
		}
		id := h.applyRule(coach.RuleHarness, projectApplied, scope...)
		h.checkScope(project, projectNow)
		// No week is saved for the project, so with transcripts gone its check
		// has a word in place of a count.
		counts := func(n int, here string) string {
			if global {
				return fmt.Sprintf("coach check counts %d%s", n, here)
			}
			return "coach check has no count" + here + ": not saved"
		}
		judged := func() string {
			t.Helper()
			_, text := h.after(id, project, projectNow)
			_, text, _ = strings.Cut(text, "judged by coach check\n")
			text, _, _ = strings.Cut(text, "\n==")
			return text
		}
		if err := os.Remove(h.transcript(11)); err != nil {
			t.Fatal(err)
		}
		if got := judged(); !strings.HasPrefix(got, "   transcripts read for 9 of 10 sessions\n   9 moments (9 of 10 sessions read); "+counts(9, "")+"\n   the verdict above counted 12 here: files are gone") ||
			!strings.HasSuffix(got, "\nno transcript left to read for 1 of 10 sessions: 0000000b\n") {
			t.Errorf("global %t, one lost:\n%s", global, got)
		}
		remove := func(from, to int) {
			t.Helper()
			for n := from; n <= to; n++ {
				if err := os.Remove(h.transcript(n)); err != nil {
					t.Fatal(err)
				}
			}
		}
		// Every session with a failure is gone, and half of the window with them.
		remove(12, 15)
		if got := judged(); !strings.Contains(got, "\n   0 moments (5 of 10 sessions read); "+counts(0, "")+"\n") {
			t.Errorf("global %t, half lost:\n%s", global, got)
		}
		remove(16, 20)
		earlier := "   the verdict above counted 12 here: files are gone or changed since\n"
		none := "   cannot be shown: none of its 10 sessions could be read\n   " + counts(0, " here") + "\n" + earlier
		if got := judged(); got != none {
			t.Errorf("global %t, all lost:\n%s", global, got)
		}
		for n := 11; n <= 20; n++ {
			if err := os.Remove(filepath.Join(h.root, "session-meta", sessionID(n)+".json")); err != nil {
				t.Fatal(err)
			}
		}
		if !global {
			// Nothing shows that the project had sessions then.
			none = "   cannot be shown: no session of these days is on record\n   coach check counts 0 here\n" + earlier
		}
		if got := judged(); got != none {
			t.Errorf("global %t, metadata lost too:\n%s", global, got)
		}
	}
}

// TestCoachCheckPrintsTheShowCommand runs the printed command through a shell,
// from paths that need quoting, and then the show it names.
func TestCoachCheckPrintsTheShowCommand(t *testing.T) {
	h := newProjectHome(t)
	h.project = filepath.Join(h.home, "work", "it's a $demo")
	if err := os.MkdirAll(h.project, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(h.home, "it's a $claude dir")
	if err := os.Symlink(h.claude, alias); err != nil {
		t.Fatal(err)
	}
	h.claude, h.root = alias, filepath.Join(alias, "usage-data")
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, 4)
	h.aggregate("2026-01-10", "2026-01-24")
	cfg := filepath.Join(h.home, "it's a $config.json")
	writeFile(t, cfg, `{"exclude_project_globs":[]}`)
	for _, project := range []string{"", h.project} {
		var scope []string
		if project != "" {
			scope = []string{"--project", project}
		}
		id := h.applyRule(coach.RuleHarness, projectApplied, scope...)
		out, err := h.checkCmd(append(scope, "--config", cfg)...)
		if err != nil {
			t.Fatal(err)
		}
		if project == "" && !strings.Contains(out, coach.OutcomeRegressed) {
			t.Fatalf("not regressed:\n%s", out)
		}
		if project != "" {
			// On the real clock later windows are complete and empty.
			if strings.Contains(out, "coach show") {
				t.Errorf("a command for a fix that did not regress:\n%s", out)
			}
			fs := checkFlags(t, h, cfg)
			out = afterCommands(fs, project, h.check(projectNow))
		}
		args := commandWords(t, out)
		want := []string{"coach", "show", "--after", id}
		want = append(append(want, scope...), "--claude-dir", h.claude, "--config", cfg, "--root", h.root)
		if !slices.Equal(args, want) {
			t.Fatalf("command %q, want %q", args, want)
		}
		before := lstree(t, h.home)
		shown, err := captureStdout(t, func() error { return cmdCoach(args[1:]) })
		if err != nil || !strings.Contains(shown, "\n   12 moments; coach check counts 12\n") {
			t.Errorf("%v\n%s", err, shown)
		}
		if lstree(t, h.home) != before {
			t.Error("show --after wrote something")
		}
		js, err := h.checkCmd(append(scope, "--json")...)
		if err != nil || !json.Valid([]byte(js)) {
			t.Errorf("--json: %v\n%s", err, js)
		}
	}
	// The ID comes from applied.jsonl, which may hold anything.
	odd := "it's a $fix"
	out := afterCommands(checkFlags(t, h, cfg), "", []coach.Verdict{{ID: odd, Outcome: coach.OutcomeRegressed}})
	if args := commandWords(t, out); len(args) < 4 || args[3] != odd {
		t.Errorf("the ID %q is %q in:\n%s", odd, args, out)
	}
	writeFile(t, cfg, `{"exclude_project_globs":["*it's a*"]}`)
	id := byRule(h.coach(), coach.RuleHarness)[0].ID
	if out, err := show("--after", id, "--root", h.root, "--claude-dir", h.claude, "--config", cfg); err != nil || !strings.Contains(out, "cannot be shown: none of its 10 sessions could be read") {
		t.Errorf("--config is not read: %v\n%s", err, out)
	}
	if out, err := show("--after", id, "--root", h.root, "--claude-dir", t.TempDir()); err != nil || !strings.Contains(out, "in place: no, CLAUDE.md no longer has its comment or its block") {
		t.Errorf("--claude-dir is not read: %v\n%s", err, out)
	}
}

// commandWords is the one command coach check printed, as a shell splits it.
func commandWords(t *testing.T, out string) []string {
	t.Helper()
	_, command, found := strings.Cut(out, "regressed, see what still happened: weekly-insights ")
	if !found || strings.Count(command, "\n") != 1 {
		t.Fatalf("no command line:\n%s", out)
	}
	words, err := exec.Command("sh", "-c", "printf '%s\\n' "+command).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s\n%s", err, words, command)
	}
	return strings.Split(strings.TrimSuffix(string(words), "\n"), "\n")
}

// TestCoachCheckSpellsOutTheProjectPath has a terminal escape in the project's
// directory, with and without a fix.
func TestCoachCheckSpellsOutTheProjectPath(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.applyProjectAt()
	odd := h.sibling("app\x1b[2J", 0).project
	spelled := filepath.Join(h.home, "work", `app\033[2J`)
	check := func(want string) {
		t.Helper()
		out, err := h.checkCmd("--project", odd)
		if err != nil || !strings.HasPrefix(out, want) || strings.Contains(out, "\x1b") {
			t.Errorf("%v\n%q\nwant the start\n%q", err, out, want)
		}
	}
	check("no applied fixes for project " + spelled + "\n")
	applied := filepath.Join(h.reports(), "coach", "applied.jsonl")
	var rec coach.Record
	if err := json.Unmarshal([]byte(readFile(t, applied)), &rec); err != nil {
		t.Fatal(err)
	}
	rec.Project = odd
	line, _ := json.Marshal(rec)
	writeFile(t, applied, string(line)+"\n")
	check("project " + spelled + "\nID ")
}

// checkFlags is the flag set coach check has after h.checkCmd's arguments.
func checkFlags(t *testing.T, h *projectHome, cfg string) *flag.FlagSet {
	t.Helper()
	fs := flag.NewFlagSet("coach check", flag.ContinueOnError)
	for _, name := range []string{"root", "config", "claude-dir"} {
		fs.String(name, "", "")
	}
	if err := fs.Parse([]string{"--root", h.root, "--config", cfg, "--claude-dir", h.claude}); err != nil {
		t.Fatal(err)
	}
	return fs
}

func TestShowAfterRefusals(t *testing.T) {
	h := newProjectHome(t)
	h.standard()
	gid, pid := h.applyRule(coach.RuleHarness, projectApplied), h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	for want, args := range map[string][]string{
		"nope was never applied":                                           {"--after", "nope"},
		"nope was never applied to " + h.project:                           {"--after", "nope", "--project", h.project},
		pid + " is a fix for a project: add --project '" + h.project + "'": {"--after", pid},
		gid + " is a global fix: leave out --project":                      {"--after", gid, "--project", h.project},
		"--after does not take --proposals":                                {"--after", gid, "--proposals", "x.json"},
		"--config needs --after":                                           {gid, "--config", "x.json"},
		`\033[2J was never applied`:                                        {"--after", "\x1b[2J"},
	} {
		if out, err := show(args...); err == nil || out != "" || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%v: %v, want %s", args, err, want)
		}
	}
	applied := filepath.Join(h.reports(), "coach", "applied.jsonl")
	saved := readFile(t, applied)
	writeFile(t, applied, strings.ReplaceAll(saved, "Read a file", "Never read a file"))
	if out, err := show("--after", gid); err == nil || out != "" || !strings.Contains(err.Error(), "matches no known signature") {
		t.Errorf("an unknown change: %v", err)
	}
	// Records from before the change was kept take it from the proposals.
	var rec coach.Record
	if err := json.Unmarshal([]byte(strings.SplitN(saved, "\n", 2)[0]), &rec); err != nil {
		t.Fatal(err)
	}
	rec.Change, rec.Title = "", ""
	b, _ := json.Marshal(rec)
	writeFile(t, applied, string(b)+"\n")
	if out, err := show("--after", gid); err != nil || !strings.Contains(out, "R3 Read before editing\n") {
		t.Errorf("an old record: %v\n%s", err, out)
	}
}
