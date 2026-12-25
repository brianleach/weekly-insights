package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

// localOnly is CLAUDE.md text the user wrote; it must never reach the model.
const localOnly = "- My own private note about the build server."

// writeLines writes v as JSON lines to path.
func writeLines[T any](t *testing.T, path string, vs []T) {
	t.Helper()
	var lines []string
	for _, v := range vs {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	writeFile(t, path, strings.Join(lines, "\n")+"\n")
}

// draftedRecord is an applied M1 record for gap m.
func draftedRecord(id string, m coach.Metric, change, label string, at time.Time, base coach.WeekCount, md string) coach.Record {
	base.Window = label
	return coach.Record{Action: coach.ActionApplied, ID: id, Rule: coach.RuleDrafted, Target: md, AppliedAt: &at,
		Label: label, Days: 7, Title: "Draft " + id, Change: change, Source: coach.SourceModel, Metric: &m,
		Baseline: &coach.Evidence{Count: base.Count, Weeks: []coach.WeekCount{base}}}
}

// stickFixture is a synthetic home with two saved 7-day snapshots, one
// applied friction draft whose rate fell, and one applied failure draft
// whose block the user deleted.
func stickFixture(t *testing.T) (string, []string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	claude := filepath.Join(home, ".claude")
	root := filepath.Join(claude, "usage-data")
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	for _, d := range []string{filepath.Join(root, "session-meta"), filepath.Join(root, "weekly"), coachDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct {
		label  string
		events int
	}{{"2026-11-29", 4}, {"2026-12-08", 1}} {
		end, _ := time.Parse("2006-01-02", s.label)
		snap := snapshot.Snapshot{
			Window: snapshot.Window{Label: s.label, Days: 7,
				Start: end.AddDate(0, 0, -7).Format(time.RFC3339), End: end.Format(time.RFC3339)},
			Sessions: snapshot.Sessions{Substantive: 12, WithFacets: 10, FacetSource: map[string]int{"canonical": 12}},
			Friction: map[string]int{"wrong_approach": s.events},
			Rates:    map[string]float64{},
		}
		b, _ := json.Marshal(snap)
		writeFile(t, filepath.Join(root, "weekly", snapshot.FileName(s.label, 7)), string(b))
	}
	md := filepath.Join(claude, "CLAUDE.md")
	applied := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	fr := "- Before a change that touches more than one file, state the approach in one line and wait for a yes."
	hk := "- When the guard hook blocks a command, read its message and change the command instead of retrying it."
	writeLines(t, filepath.Join(coachDir, "applied.jsonl"), []coach.Record{
		draftedRecord("d00000000001", coach.Metric{Kind: coach.MetricFriction, Key: "wrong_approach"}, fr, "2026-11-29", applied,
			coach.WeekCount{Count: 4, Rate: 0.4}, md),
		draftedRecord("d00000000002", coach.Metric{Kind: coach.MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}, hk,
			"2026-11-29", applied, coach.WeekCount{Count: 5}, md),
	})
	writeFile(t, md, "# Mine\n\n"+localOnly+"\n\n"+coach.ManagedHeading+"\n\n<!-- weekly-insights:d00000000001 2026-11-30 model-drafted -->\n"+
		fr+"\n<!-- weekly-insights:d00000000002 2026-11-30 model-drafted -->\n")
	return home, []string{"--root", root}
}

// TestCoachCheckDraftedFixes: the friction draft is judged on its gap's
// rate, the failure draft whose block is gone is removed, and the rule
// column reads M1.
func TestCoachCheckDraftedFixes(t *testing.T) {
	home, args := stickFixture(t)
	var out bytes.Buffer
	if err := cmdCoachCheck(&out, args); err != nil {
		t.Fatal(err)
	}
	t.Logf("coach check:\n%s", out.String())
	latest, err := coach.LatestVerdicts(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	if v := latest["d00000000001"]; v.Outcome != coach.OutcomeStuck || v.Reason != "0.4/session to 0.1/session, 10 of 12 facets read" {
		t.Errorf("friction draft %+v", v)
	}
	if v := latest["d00000000002"]; v.Outcome != coach.OutcomeRemoved || !strings.Contains(v.Reason, "keeps the comment but its block is gone") {
		t.Errorf("failure draft %+v", v)
	}
	if strings.Count(out.String(), " M1 ") != 2 || !strings.Contains(out.String(), " 0.4 ") || !strings.Contains(out.String(), " 0.1 ") {
		t.Errorf("table:\n%s", out.String())
	}
	page := coach.HTMLWith(coach.Result{}, []coach.Verdict{latest["d00000000001"]}, "Coach")
	if !strings.Contains(page, `<span class="badge">model-drafted</span>`) || !strings.Contains(page, `<td class="verdict">stuck</td>`) {
		t.Errorf("coach page:\n%s", page)
	}

	var hist bytes.Buffer
	if err := cmdCoachHistory(&hist, nil); err != nil {
		t.Fatal(err)
	}
	t.Logf("coach history:\n%s", hist.String())
	if !strings.Contains(hist.String(), "model drafts overall: 1 stuck, 1 rejected of 2 decided (2 fixes)") {
		t.Errorf("history:\n%s", hist.String())
	}
}

// TestAppliedNotesForDraftedFixes: a friction draft lands on the friction
// chart and a failure draft on failures per session, labelled model-drafted,
// and on no other chart.
func TestAppliedNotesForDraftedFixes(t *testing.T) {
	home, _ := stickFixture(t)
	p, err := store.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := snapshot.List(p)
	if err != nil {
		t.Fatal(err)
	}
	notes := appliedNotes(filepath.Join(home, "claude-weekly-insights"), snaps)
	got := map[string]string{}
	for _, n := range notes {
		got[n.Label] = n.Metric
	}
	want := map[string]string{
		"applied (model-drafted): Draft d00000000001": snapshot.RateFrictionPerSession,
		"applied (model-drafted): Draft d00000000002": "failures_per_session",
	}
	if len(got) != 2 || got["applied (model-drafted): Draft d00000000001"] != want["applied (model-drafted): Draft d00000000001"] ||
		got["applied (model-drafted): Draft d00000000002"] != want["applied (model-drafted): Draft d00000000002"] {
		t.Fatalf("notes %+v", notes)
	}
	page := report.TrendHTMLWith(snaps, notes)
	for _, c := range strings.Split(page, `<div class="chart-card">`)[1:] {
		title, _, _ := strings.Cut(strings.TrimPrefix(c, `<div class="chart-title">`), " <span")
		title, _, _ = strings.Cut(title, "</div>")
		fr, hk := strings.Contains(c, "Draft d00000000001"), strings.Contains(c, "Draft d00000000002")
		if fr != (title == "Friction events / session") || hk != (title == "Failures / session") {
			t.Errorf("chart %q: friction note %t, failure note %t", title, fr, hk)
		}
	}
}

// seedDrafts writes applied.jsonl and checks.jsonl under home for drafted
// fixes of gap m ending as named, and a CLAUDE.md with the user's own text.
func seedDrafts(t *testing.T, home string, m coach.Metric, outcomes map[string]string) {
	t.Helper()
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	if err := os.MkdirAll(coachDir, 0o700); err != nil {
		t.Fatal(err)
	}
	md := filepath.Join(home, ".claude", "CLAUDE.md")
	var recs []coach.Record
	var vs []coach.Verdict
	i := 0
	words := map[string]string{"e00000000001": "alpha", "e00000000002": "bravo", "e00000000003": "charlie",
		"e00000000004": "delta", "e00000000005": "echo"}
	for _, id := range []string{"e00000000001", "e00000000002", "e00000000003", "e00000000004", "e00000000005"} {
		o, ok := outcomes[id]
		if !ok {
			continue
		}
		at := time.Date(2025, 11, 1+7*i, 9, 0, 0, 0, time.UTC)
		i++
		recs = append(recs, draftedRecord(id, m, "- Earlier drafted wording "+words[id]+".", at.Format("2006-01-02"), at, coach.WeekCount{Count: 4}, md))
		if o == coach.OutcomeReverted {
			back := at.Add(time.Hour)
			recs = append(recs, coach.Record{Action: coach.ActionReverted, ID: id, Rule: coach.RuleDrafted, Target: md, RevertedAt: &back})
			continue
		}
		vs = append(vs, coach.Verdict{ID: id, Rule: coach.RuleDrafted, Outcome: o, Reason: "synthetic", CheckedAt: at.AddDate(0, 0, 8)})
	}
	writeLines(t, filepath.Join(coachDir, "applied.jsonl"), recs)
	writeLines(t, filepath.Join(coachDir, "checks.jsonl"), vs)
	writeFile(t, md, "# Mine\n\n"+localOnly+"\n")
}

// TestCoachDraftSendsEarlierDrafts: the dry-run stdin carries the rejected
// and stuck earlier drafts for the gap, labelled and capped, and no other
// CLAUDE.md text.
func TestCoachDraftSendsEarlierDrafts(t *testing.T) {
	home, args, sentinel, _ := draftFixture(t, draftReply)
	seedDrafts(t, home, coach.Metric{Kind: coach.MetricFriction, Key: "wrong_approach"}, map[string]string{
		"e00000000001": coach.OutcomeReverted, "e00000000002": coach.OutcomeRemoved, "e00000000003": coach.OutcomeStuck,
		"e00000000004": coach.OutcomeRegressed, "e00000000005": coach.OutcomeReverted,
	})
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft", "--dry-run")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --draft --dry-run:\n%s", out)
	for _, want := range []string{
		coach.RejectedDraftLabel + ": - Earlier drafted wording echo.\n" +
			coach.RejectedDraftLabel + ": - Earlier drafted wording delta.\n" +
			coach.RejectedDraftLabel + ": - Earlier drafted wording bravo.\n" +
			coach.WorkedDraftLabel + ": - Earlier drafted wording charlie.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdin lacks %q", want)
		}
	}
	if strings.Contains(out, "alpha") || strings.Contains(out, localOnly) || strings.Contains(out, "# Mine") ||
		strings.Contains(out, "have not stuck yet") {
		t.Errorf("stdin carries a capped draft, CLAUDE.md text, or the not-stuck line")
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("dry run ran the claude binary")
	}
}

// TestCoachDraftSkipsSuppressedKind: a gap whose earlier drafts were all
// rejected is not drafted, and the note says why.
func TestCoachDraftSkipsSuppressedKind(t *testing.T) {
	home, args, sentinel, _ := draftFixture(t, draftReply)
	seedDrafts(t, home, coach.Metric{Kind: coach.MetricFriction, Key: "wrong_approach"}, map[string]string{
		"e00000000001": coach.OutcomeReverted, "e00000000002": coach.OutcomeRemoved,
		"e00000000003": coach.OutcomeRegressed, "e00000000004": coach.OutcomeReverted,
	})
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --draft:\n%s", out)
	if !strings.Contains(out, "note: drafts for friction:wrong_approach were rejected 4 of 4 times; not drafting it again; `coach history` shows them") {
		t.Errorf("no suppression note:\n%s", out)
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Error("the only gap was suppressed, yet claude ran")
	}
	if strings.Contains(out, "[model-drafted]") {
		t.Errorf("a suppressed gap was drafted:\n%s", out)
	}
}

// TestCoachDraftWarnsWhenDraftsNeverStuck: with four decided drafts of
// another gap and none stuck, the line prints first and the call still
// runs.
func TestCoachDraftWarnsWhenDraftsNeverStuck(t *testing.T) {
	home, args, sentinel, stdin := draftFixture(t, draftReply)
	seedDrafts(t, home, coach.Metric{Kind: coach.MetricFailure, Class: failures.ClassMCPError, Key: "tracker"}, map[string]string{
		"e00000000001": coach.OutcomeReverted, "e00000000002": coach.OutcomeRemoved,
		"e00000000003": coach.OutcomeHolding, "e00000000004": coach.OutcomeRegressed,
	})
	out, err := captureStdout(t, func() error { return cmdCoach(append(args, "--draft", "--no-learn")) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("coach --draft:\n%s", out)
	line := "model-drafted fixes have not stuck yet (0 of 4); drafting anyway because --draft was given\n"
	if !strings.HasPrefix(out, line) {
		t.Errorf("output does not start with the line:\n%s", out)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatal("--draft did not run the claude binary")
	}
	sent, _ := os.ReadFile(stdin)
	if !strings.HasPrefix(string(sent), "Gap: friction:wrong_approach\n") || strings.Contains(string(sent), "Earlier drafted wording") {
		t.Errorf("stdin %q", sent)
	}
	if !strings.Contains(out, "M1 [model-drafted] Confirm the approach first") {
		t.Errorf("draft not kept:\n%s", out)
	}
}
