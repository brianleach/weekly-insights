package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

// checkFixture builds a synthetic home with three saved 7-day snapshots, a
// CLAUDE.md and settings.json, and an applied.jsonl whose records each land
// on a different verdict. It returns the home and the --root flag.
func checkFixture(t *testing.T) (string, []string) {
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
	harness := "- Read a file before editing or overwriting it."
	unverified := "- Before reporting a task done, state how you verified it: the command you ran and what it showed. If you could not verify it, say so."
	corr := `- Recurring correction, follow it without being reminded: "Use the Makefile targets."`
	shell := "- Check that a path exists before reading or running it, and prefer absolute paths."
	preference := "- When the user states a preference, follow it for the rest of the session instead of going back to your default."
	for _, s := range []struct {
		label, src string
		rate       float64
		corrs      int
	}{{"2026-11-22", "builtin", 0.3, 0}, {"2026-11-29", "canonical", 0.3, 2}, {"2026-12-08", "canonical", 0.35, 6}} {
		end, _ := time.Parse("2006-01-02", s.label)
		snap := snapshot.Snapshot{
			Window: snapshot.Window{Label: s.label, Days: 7,
				Start: end.AddDate(0, 0, -7).Format(time.RFC3339), End: end.Format(time.RFC3339)},
			Sessions: snapshot.Sessions{Substantive: 12, WithFacets: 12, FacetSource: map[string]int{s.src: 12}},
			Rates:    map[string]float64{snapshot.RateUnverifiedClaim: s.rate},
		}
		for i := 0; i < s.corrs; i++ {
			snap.UserCorrections = append(snap.UserCorrections,
				snapshot.UserCorrection{Session: string(rune('a' + i)), Quote: "use the makefile targets"})
		}
		b, _ := json.Marshal(snap)
		writeFile(t, filepath.Join(root, "weekly", snapshot.FileName(s.label, 7)), string(b))
	}
	// The sessions of the last window, their transcripts without a failure.
	transcripts := filepath.Join(claude, "projects", "-work-demo")
	if err := os.MkdirAll(transcripts, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		id := sessionID(i)
		writeFile(t, filepath.Join(root, "session-meta", id+".json"), fmt.Sprintf(
			`{"session_id":%q,"project_path":"/work/demo","start_time":"2026-12-05T10:00:00Z","duration_minutes":30,"user_message_count":10}`, id))
		writeFile(t, filepath.Join(transcripts, id+".jsonl"), "{}\n")
	}
	applied := time.Date(2026, 11, 30, 9, 15, 0, 0, time.UTC)
	late := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	md := filepath.Join(claude, "CLAUDE.md")
	rec := func(id, rule, change, label string, at *time.Time, base coach.WeekCount) coach.Record {
		base.Window = label
		return coach.Record{Action: coach.ActionApplied, ID: id, Rule: rule, Target: md, AppliedAt: at, Label: label,
			Days: 7, Change: change, Baseline: &coach.Evidence{Count: base.Count, Weeks: []coach.WeekCount{base}}}
	}
	allow := rec("444444444444", coach.RuleDenied, "Bash(git log:*)", "2026-12-08", &late, coach.WeekCount{Count: 3})
	allow.Target = filepath.Join(claude, "settings.json")
	recs := []coach.Record{
		rec("111111111111", coach.RuleHarness, harness, "2026-11-29", &applied, coach.WeekCount{Count: 6}),
		rec("222222222222", coach.RuleFriction, unverified, "2026-11-29", &applied, coach.WeekCount{Count: 12, Rate: 0.3}),
		rec("333333333333", coach.RuleCorrection, corr, "2026-11-29", &applied, coach.WeekCount{Count: 2}),
		allow,
		rec("555555555555", coach.RuleShell, shell, "2026-11-29", &applied, coach.WeekCount{Count: 5}),
		rec("666666666666", coach.RuleFriction, preference, "2026-11-22", &applied, coach.WeekCount{Count: 4, Rate: 0.4}),
		rec("777777777777", coach.RuleHarness, harness, "2026-11-29", &applied, coach.WeekCount{Count: 3}),
		{Action: coach.ActionReverted, ID: "777777777777", RevertedAt: &applied},
	}
	var lines []string
	for _, r := range recs {
		b, _ := json.Marshal(r)
		lines = append(lines, string(b))
	}
	writeFile(t, filepath.Join(coachDir, "applied.jsonl"), strings.Join(lines, "\n")+"\n")
	block := func(id, change string) string {
		return "<!-- weekly-insights:" + id + " 2026-11-30 -->\n" + change + "\n"
	}
	writeFile(t, md, "# Mine\n\n"+coach.ManagedHeading+"\n\n"+block("111111111111", harness)+block("222222222222", unverified)+
		block("333333333333", corr)+block("666666666666", preference))
	writeFile(t, filepath.Join(claude, "settings.json"), `{"permissions":{"allow":["Bash(git log:*)"]}}`)
	return home, []string{"--root", root}
}

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestCmdCoachCheckOutcomes runs coach check over the multi-outcome fixture:
// one verdict per outcome, the reverted ID skipped, the Claude config
// directory untouched and checks.jsonl appended, never rewritten.
func TestCmdCoachCheckOutcomes(t *testing.T) {
	home, args := checkFixture(t)
	claude := tree(t, filepath.Join(home, ".claude"))
	var out bytes.Buffer
	if err := cmdCoachCheck(&out, args); err != nil {
		t.Fatal(err)
	}
	t.Logf("coach check:\n%s", out.String())
	want := map[string]string{
		"111111111111": coach.OutcomeStuck, "222222222222": coach.OutcomeHolding, "333333333333": coach.OutcomeRegressed,
		"444444444444": coach.OutcomeNotYet, "555555555555": coach.OutcomeRemoved, "666666666666": coach.OutcomeUnmeasurable,
	}
	latest, err := coach.LatestVerdicts(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for id, v := range latest {
		got[id] = v.Outcome
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("verdicts %v, want %v\n%s", got, want, out.String())
	}
	for id := range want {
		if !strings.Contains(out.String(), id) {
			t.Errorf("table lacks %s", id)
		}
	}
	if !reflect.DeepEqual(tree(t, filepath.Join(home, ".claude")), claude) {
		t.Fatal("coach check changed the Claude config directory")
	}
	path := filepath.Join(home, "claude-weekly-insights", "coach", "checks.jsonl")
	first, _ := os.ReadFile(path)
	if err := cmdCoachCheck(&bytes.Buffer{}, append(args, "--json")); err != nil {
		t.Fatal(err)
	}
	second, _ := os.ReadFile(path)
	if !bytes.HasPrefix(second, first) || bytes.Count(second, []byte("\n")) != 12 {
		t.Fatalf("checks.jsonl rewritten or wrong length:\n%s", second)
	}
}

// TestAppliedNotesLandOnTheTargetChart draws the fixture's applied fixes on
// the trend page: each annotation sits on its own metric's chart only.
func TestAppliedNotesLandOnTheTargetChart(t *testing.T) {
	home, _ := checkFixture(t)
	p, err := store.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	snaps, err := snapshot.List(p)
	if err != nil || len(snaps) != 3 {
		t.Fatalf("snapshots %d %v", len(snaps), err)
	}
	notes := appliedNotes(filepath.Join(home, "claude-weekly-insights"), snaps)
	if len(notes) != 5 {
		t.Fatalf("want one note per active fix with a week, got %+v", notes)
	}
	page := report.TrendHTMLWith(snaps, notes)
	cards := map[string]string{}
	for _, c := range strings.Split(page, `<div class="chart-card">`)[1:] {
		title, _, _ := strings.Cut(strings.TrimPrefix(c, `<div class="chart-title">`), " <span")
		title, _, _ = strings.Cut(title, "</div>")
		cards[title] = c
	}
	label := "applied: 222222222222"
	for title, c := range cards {
		if strings.Contains(c, label) != (title == "Unverified claims / session") {
			t.Errorf("chart %q: annotation present = %t", title, strings.Contains(c, label))
		}
	}
	if !strings.Contains(cards["Self-inflicted share of failures"], "applied: 111111111111") {
		t.Error("R3 fix not on the self-inflicted chart")
	}
}

// TestCoachPageShowsVerdicts renders coach.html as the week bundle does,
// with the applied fixes above the proposals.
func TestCoachPageShowsVerdicts(t *testing.T) {
	home, args := checkFixture(t)
	if err := cmdCoachCheck(&bytes.Buffer{}, args); err != nil {
		t.Fatal(err)
	}
	latest, err := coach.LatestVerdicts(filepath.Join(home, "claude-weekly-insights"))
	if err != nil {
		t.Fatal(err)
	}
	vs := []coach.Verdict{latest["111111111111"], latest["555555555555"]}
	page := coach.HTMLWith(coach.Result{Proposals: []coach.Proposal{{ID: "999999999999", Title: "New one", Status: coach.StatusNew}}}, vs, "Coach")
	applied, proposals := strings.Index(page, "Applied fixes"), strings.Index(page, "New one")
	if applied < 0 || proposals < applied {
		t.Fatalf("applied fixes not above proposals:\n%s", page)
	}
	for _, want := range []string{`<td class="verdict">stuck</td>`, `<td class="verdict">removed</td>`, "6 to 0"} {
		if !strings.Contains(page, want) {
			t.Errorf("coach page lacks %q", want)
		}
	}
}

// TestFillChangesFromProposals completes applied records written before apply
// kept the change text: the broken proposals file is skipped, the valid one
// supplies the title, change and day count, and records that already carry a
// change are left alone.
func TestFillChangesFromProposals(t *testing.T) {
	reports := t.TempDir()
	coachDir := filepath.Join(reports, "coach")
	if err := os.MkdirAll(coachDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(coachDir, "proposals-7d-2026-11-22.json"), "{ not json")
	b, err := json.Marshal(coach.Result{Proposals: []coach.Proposal{
		{ID: "111111111111", Title: "Read before edit", Change: "- Read a file before editing or overwriting it.", Status: coach.StatusNew},
		{ID: "222222222222", Title: "Say how you verified", Change: "- State how you verified it.", Status: coach.StatusNew},
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(coachDir, "proposals-7d-2026-11-29.json"), string(b))

	recs := []coach.Record{
		{Action: coach.ActionApplied, ID: "111111111111", Label: "2026-11-29"},
		{Action: coach.ActionApplied, ID: "222222222222", Label: "2026-11-29", Days: 14},
		{Action: coach.ActionApplied, ID: "333333333333", Label: "2026-11-29", Title: "Kept", Change: "- Already here."},
	}
	fillChanges(reports, recs)

	if recs[0].Title != "Read before edit" || recs[0].Change != "- Read a file before editing or overwriting it." {
		t.Errorf("record 0 not filled: %q / %q", recs[0].Title, recs[0].Change)
	}
	if recs[0].Days != 7 {
		t.Errorf("record 0 days %d, want 7 from the file name", recs[0].Days)
	}
	if recs[1].Change != "- State how you verified it." || recs[1].Days != 14 {
		t.Errorf("record 1 = %q / %d, want the filled change and its own days", recs[1].Change, recs[1].Days)
	}
	if recs[2].Title != "Kept" || recs[2].Change != "- Already here." || recs[2].Days != 0 {
		t.Errorf("record 2 overwritten: %q / %q / %d", recs[2].Title, recs[2].Change, recs[2].Days)
	}
}

// TestCmdCoachCheckFlagErrors covers the two early exits: an unknown flag
// and a config file that is not JSON. Neither writes a report.
func TestCmdCoachCheckFlagErrors(t *testing.T) {
	_, args := checkFixture(t)
	var out bytes.Buffer
	if err := cmdCoachCheck(&out, []string{args[0], args[1], "--nope"}); err == nil {
		t.Fatal("unknown flag: want an error")
	}
	bad := filepath.Join(t.TempDir(), "config.json")
	writeFile(t, bad, "{not json")
	out.Reset()
	if err := cmdCoachCheck(&out, []string{args[0], args[1], "--config", bad}); err == nil {
		t.Fatal("malformed config: want an error")
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %q on a flag error", out.String())
	}
}

// TestCmdCoachCheckWithoutHome fails before reading any record when the home
// directory that holds the reports cannot be resolved.
func TestCmdCoachCheckWithoutHome(t *testing.T) {
	_, args := checkFixture(t)
	t.Setenv("HOME", "")
	var out bytes.Buffer
	err := cmdCoachCheck(&out, args)
	if err == nil || !strings.Contains(err.Error(), "HOME") {
		t.Fatalf("want a home-directory error, got %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("wrote %q without a home directory", out.String())
	}
}

// TestCmdCoachCheckReportsAppendError blocks the verdict file behind coach
// check: the append error reaches the caller and no table is printed.
func TestCmdCoachCheckReportsAppendError(t *testing.T) {
	home, args := checkFixture(t)
	checks := filepath.Join(home, "claude-weekly-insights", "coach", "checks.jsonl")
	if err := os.MkdirAll(checks, 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := cmdCoachCheck(&out, args)
	if err == nil {
		t.Fatalf("want an error, got output %q", out.String())
	}
	if !strings.Contains(err.Error(), "checks.jsonl") {
		t.Errorf("error %q does not name the file it could not write", err)
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on the error path", out.String())
	}
}

// TestCmdCoachCheckReportsOwnCheckError blocks the records of the tracked lines
// behind the own-line half of coach check: the applied fixes are still judged
// and appended, then the unreadable file stops the command before it prints.
func TestCmdCoachCheckReportsOwnCheckError(t *testing.T) {
	home, args := checkFixture(t)
	coachDir := filepath.Join(home, "claude-weekly-insights", "coach")
	// Whichever name the tracked lines are kept under, reading it fails.
	for _, name := range []string{"tracked.jsonl", "tracked-lines.jsonl", "track.jsonl", "own.jsonl", "lines.jsonl"} {
		if err := os.Mkdir(filepath.Join(coachDir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	var out bytes.Buffer
	err := cmdCoachCheck(&out, args)
	if err == nil {
		t.Fatalf("want the tracked-line check error, got output %q", out.String())
	}
	if out.Len() != 0 {
		t.Errorf("wrote %q on the error path", out.String())
	}
	b, readErr := os.ReadFile(filepath.Join(coachDir, "checks.jsonl"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if n := bytes.Count(b, []byte("\n")); n != 6 {
		t.Errorf("checks.jsonl has %d verdicts, want the 6 applied fixes judged before the error", n)
	}
}
