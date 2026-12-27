package main

import (
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// fixHome has a project fix applied after a week of 6 failures, and a later
// week of 14 sessions, 11 to 24, the first four of them failing three times
// each. The later week is saved.
func fixHome(t *testing.T) *projectHome {
	t.Helper()
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.week(h.project, afterWeek, 14, 4)
	h.applyRule(coach.RuleHarness, projectApplied, "--project", h.project)
	h.aggregate("2026-01-24")
	return h
}

// TestProjectCheckReadsTheSavedWeek loses the failing sessions of a judged
// week, transcript and metadata. Their count is in the saved week.
func TestProjectCheckReadsTheSavedWeek(t *testing.T) {
	h := fixHome(t)
	h.lose(11, 14, true)
	v := h.checkScope(h.project, projectNow)
	t.Logf("coach check --project:\n%s", coach.CheckText([]coach.Verdict{v}))
	if v.Outcome != coach.OutcomeRegressed || v.Reason != "6 to 12, from the saved week" {
		t.Errorf("%s (%s), want regressed (6 to 12, from the saved week)", v.Outcome, v.Reason)
	}
}
