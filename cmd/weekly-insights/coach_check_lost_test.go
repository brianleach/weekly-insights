package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
)

// lostHome has a fix applied after a week of 6 failures, and a later week of
// ten sessions, 11 to 20, the first bad of them failing three times each. It
// returns the fix's ID, and the project, empty for a global fix.
func lostHome(t *testing.T, global bool, bad int) (h *projectHome, id, project string) {
	t.Helper()
	h = newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 10, bad)
	if global {
		h.aggregate("2026-01-10", "2026-01-24")
		return h, h.applyRule(coach.RuleHarness, projectApplied), ""
	}
	return h, h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project), h.project
}

// lose deletes the transcripts of sessions from to to, and their metadata.
func (h *projectHome) lose(from, to int, metadata bool) {
	h.t.Helper()
	for n := from; n <= to; n++ {
		files := []string{h.transcript(n)}
		if metadata {
			files = append(files, filepath.Join(h.root, "session-meta", sessionID(n)+".json"))
		}
		for _, f := range files {
			if err := os.Remove(f); err != nil {
				h.t.Fatal(err)
			}
		}
	}
}

// TestCoachCheckLostTranscripts deletes all, half and none of a judged week,
// for a global and a project fix.
func TestCoachCheckLostTranscripts(t *testing.T) {
	for _, c := range []struct {
		name     string
		bad      int
		from, to int // sessions whose transcripts are lost
		want     string
		reason   string
	}{
		{"full", 0, 1, 0, coach.OutcomeStuck, "6 to 0"},
		{"half, the failures lost", 4, 11, 15, coach.OutcomeUnmeasurable, "window 2026-01-24: 5 of 10 transcripts read"},
		{"half, the failures left", 4, 16, 20, coach.OutcomeRegressed, "6 to 12, 5 of 10 transcripts read"},
		{"none", 4, 11, 20, coach.OutcomeUnmeasurable, "window 2026-01-24: 0 of 10 transcripts read"},
		// The baseline was counted when the fix was applied.
		{"only the baseline week lost", 0, 1, 10, coach.OutcomeStuck, "6 to 0"},
	} {
		for _, scope := range []string{"global", "project", "global, metadata lost"} {
			t.Run(c.name+", "+scope, func(t *testing.T) {
				h, _, project := lostHome(t, scope != "project", c.bad)
				h.lose(c.from, c.to, scope == "global, metadata lost")
				if v := h.checkScope(project, projectNow); v.Outcome != c.want || v.Reason != c.reason {
					t.Errorf("%s (%s), want %s (%s)", v.Outcome, v.Reason, c.want, c.reason)
				}
			})
		}
	}
}

// TestCoachCheckUnreadableMetadata: a window whose sessions cannot be listed
// is not a week without failures.
func TestCoachCheckUnreadableMetadata(t *testing.T) {
	h, _, _ := lostHome(t, true, 4)
	dir := filepath.Join(h.root, "session-meta")
	h.lose(11, 20, true)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "")
	if v := h.checkScope("", projectNow); v.Outcome != coach.OutcomeUnmeasurable || !strings.Contains(v.Reason, "0 of 10 transcripts read") {
		t.Errorf("%+v", v)
	}
}

// TestCoachCheckSessionsThatAreNotLost saves the week with sessions the config
// leaves out by the time of the check, or with one that is gone by then but
// was too short to count.
func TestCoachCheckSessionsThatAreNotLost(t *testing.T) {
	for _, short := range []bool{false, true} {
		h := newProjectHome(t)
		h.week(h.project, baseWeek, 10, 2)
		h.week(h.project, afterWeek, 10, 0)
		if short {
			h.add(h.project, afterWeek, nil)
			meta := filepath.Join(h.root, "session-meta", sessionID(h.sessions)+".json")
			writeFile(t, meta, strings.Replace(readFile(t, meta), `"user_message_count":10`, `"user_message_count":1`, 1))
		} else {
			h.week(filepath.Join(h.home, "work", "vendor"), afterWeek, 5, 0)
		}
		h.aggregate("2026-01-10", "2026-01-24")
		if short {
			h.lose(h.sessions, h.sessions, true)
		}
		h.applyRule(coach.RuleHarness, projectApplied)
		vs, err := runCoachCheck(h.paths(), store.Config{ExcludeProjectGlobs: []string{"*/vendor"}}, h.reports(), h.claude, projectNow)
		if err != nil || len(vs) != 1 || vs[0].Outcome != coach.OutcomeStuck || vs[0].Incomplete != nil {
			t.Errorf("short %t: %v %+v", short, err, vs)
		}
	}
}

// TestLostWeekKeepsTheEarlierVerdict checks a regressed fix, loses the week and
// checks again: the history, the ranking and coach show still go by regressed,
// and both lines are in checks.jsonl.
func TestLostWeekKeepsTheEarlierVerdict(t *testing.T) {
	for _, global := range []bool{true, false} {
		t.Run(fmt.Sprintf("global %t", global), func(t *testing.T) {
			h, id, project := lostHome(t, global, 4)
			scope, checks := []string{}, filepath.Join(h.reports(), "coach", "checks.jsonl")
			load := func() (coach.History, error) { return loadHistory(h.reports()) }
			if !global {
				scope, checks = []string{"--project", project}, h.projectChecks()
				load = func() (coach.History, error) { return loadProjectHistory(h.reports(), project) }
			}
			state := func() (coach.KindHistory, coach.Proposal) {
				t.Helper()
				hist, err := load()
				if err != nil || len(hist.Kinds) != 1 {
					t.Fatalf("%v %+v", err, hist)
				}
				ps := byRule(h.coach(scope...), coach.RuleHarness)
				if len(ps) != 1 {
					t.Fatalf("proposals %+v", ps)
				}
				return hist.Kinds[0], ps[0]
			}
			h.checkScope(project, projectNow)
			first := readFile(t, checks)
			kind, proposal := state()
			if kind.Regressed != 1 || proposal.Status != coach.StatusReapplySuggested {
				t.Fatalf("before: %+v, %+v", kind, proposal)
			}

			h.lose(11, 20, false)
			v := h.checkScope(project, projectNow.AddDate(0, 0, 1))
			t.Logf("coach check:\n%s", coach.CheckText([]coach.Verdict{v}))
			if v.Outcome != coach.OutcomeUnmeasurable {
				t.Fatalf("%+v", v)
			}
			// No week is saved for the project, which only its own check says.
			incomplete := `"incomplete":[{"window":"2026-01-24","of":"transcripts","read":0,"expected":10}]`
			if !global {
				incomplete = `"incomplete":[{"window":"2026-01-24","of":"transcripts","read":0,"expected":10,"gap":"not saved"}]`
			}
			if all := readFile(t, checks); !strings.HasPrefix(all, first) || strings.Count(all, "\n") != 2 || !strings.Contains(all, incomplete) {
				t.Errorf("checks.jsonl:\n%s", all)
			}
			afterKind, afterProposal := state()
			if afterKind != kind || !reflect.DeepEqual(afterProposal, proposal) {
				t.Errorf("the lost week counted:\n%+v\n%+v\nbefore:\n%+v\n%+v", afterKind, afterProposal, kind, proposal)
			}
			if _, text := h.after(id, project, projectNow.AddDate(0, 0, 1)); !strings.Contains(text, "verdict:  regressed, 6 to 12") ||
				!strings.Contains(text, "the verdict above counted 12 here: files are gone or changed since") {
				t.Errorf("coach show --after:\n%s", text)
			}
		})
	}
}

// TestLostWeekAfterAFixIsPutBack takes the fix out of CLAUDE.md, checks, puts it
// back and loses the week: the coach no longer calls the fix removed.
func TestLostWeekAfterAFixIsPutBack(t *testing.T) {
	for _, global := range []bool{true, false} {
		t.Run(fmt.Sprintf("global %t", global), func(t *testing.T) {
			h, _, project := lostHome(t, global, 4)
			scope, md := []string{}, filepath.Join(h.claude, "CLAUDE.md")
			load := func() (coach.History, error) { return loadHistory(h.reports()) }
			if !global {
				scope, md = []string{"--project", project}, filepath.Join(project, "CLAUDE.md")
				load = func() (coach.History, error) { return loadProjectHistory(h.reports(), project) }
			}
			state := func(outcome, status string, removed int) {
				t.Helper()
				hist, err := load()
				if err != nil || len(hist.Kinds) != 1 || hist.Kinds[0].Removed != removed || hist.Fixes[0].Episodes[0].Outcome != outcome {
					t.Errorf("history: %v %+v", err, hist)
				}
				if ps := byRule(h.coach(scope...), coach.RuleHarness); len(ps) != 1 || ps[0].Status != status {
					t.Errorf("want %s, proposals %+v", status, ps)
				}
			}
			applied := readFile(t, md)
			writeFile(t, md, "# Mine\n")
			if v := h.checkScope(project, projectNow); v.Outcome != coach.OutcomeRemoved {
				t.Fatalf("%+v", v)
			}
			state(coach.OutcomeRemoved, coach.StatusReapplySuggested, 1)

			writeFile(t, md, applied)
			h.lose(11, 20, false)
			if v := h.checkScope(project, projectNow.AddDate(0, 0, 1)); v.Outcome != coach.OutcomeUnmeasurable {
				t.Fatalf("%+v", v)
			}
			state(coach.OutcomeUnmeasurable, coach.StatusAlreadyPresent, 0)
		})
	}
}
