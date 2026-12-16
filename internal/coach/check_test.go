package coach

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// checkSnap is a synthetic 7-day snapshot ending at label.
func checkSnap(label string, n int, src string) snapshot.Snapshot {
	end, _ := time.Parse("2006-01-02", label)
	return snapshot.Snapshot{
		Window: snapshot.Window{Label: label, Days: 7,
			Start: end.AddDate(0, 0, -7).Format(time.RFC3339), End: end.Format(time.RFC3339)},
		Sessions: snapshot.Sessions{Substantive: n, FacetSource: map[string]int{src: n}},
		Rates:    map[string]float64{},
	}
}

// checkRec is an applied record whose baseline window 2026-11-29 counted
// before.
func checkRec(rule, change string, before WeekCount) Record {
	before.Window = "2026-11-29"
	return Record{Action: ActionApplied, ID: "aaaaaaaaaaaa", Rule: rule, Target: "/c/CLAUDE.md", AppliedAt: &applyNow,
		Label: "2026-11-29", Days: 7, Title: "t", Change: change,
		Baseline: &Evidence{Count: before.Count, Weeks: []WeekCount{before}}}
}

func mdWith(id, change string) string {
	return "# Mine\n\n" + ManagedHeading + "\n\n<!-- weekly-insights:" + id + " 2026-11-30 -->\n" + change + "\n"
}

// failing returns n failures of one kind for every window.
func failing(n int, f failures.Failure) func(snapshot.Snapshot) []failures.Failure {
	return func(snapshot.Snapshot) []failures.Failure {
		out := make([]failures.Failure, n)
		for i := range out {
			out[i] = f
		}
		return out
	}
}

type checkCase struct {
	name  string
	rec   Record
	snaps []snapshot.Snapshot
	fails func(snapshot.Snapshot) []failures.Failure
	files Files
	want  string
	inWhy string
}

func TestCheckOutcomes(t *testing.T) {
	harness := harnessFixes["edit_before_read"].change
	shell := shellFixes["no_such_file"].change
	unverified := frictionRates[0].change
	corr := `- Recurring correction, follow it without being reminded: "Use the Makefile targets."`
	base := checkSnap("2026-11-29", 12, "canonical")
	week := func(src string, n int) []snapshot.Snapshot {
		return []snapshot.Snapshot{base, checkSnap("2026-12-08", n, src)}
	}
	edit := failures.Failure{Class: failures.ClassHarnessRule, Detail: "edit_before_read"}
	nofile := failures.Failure{Class: failures.ClassShellError, ShellSignature: "no_such_file"}
	denied := failures.Failure{Class: failures.ClassClassifierDenied, Tool: "Bash", Command: "git status -s"}
	allowRec := checkRec(RuleDenied, "Bash(git status:*)", WeekCount{Count: 3})
	allowRec.Target = "/c/settings.json"

	cases := []checkCase{
		{"stuck", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 12), failing(1, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeStuck, "6 to 1"},
		{"two events is noise", checkRec(RuleShell, shell, WeekCount{Count: 4}), week("canonical", 12), failing(2, nofile),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", shell)}, OutcomeHolding, "noise floor"},
		{"three events above 25 percent is not noise", checkRec(RuleShell, shell, WeekCount{Count: 4}), week("canonical", 12), failing(1, nofile),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", shell)}, OutcomeStuck, "4 to 1"},
		{"under 25 percent is noise", checkRec(RuleShell, shell, WeekCount{Count: 20}), week("canonical", 12), failing(16, nofile),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", shell)}, OutcomeHolding, "noise floor"},
		{"regressed", allowRec, week("canonical", 12), failing(7, denied),
			Files{Allow: []string{"Bash(git status:*)"}}, OutcomeRegressed, "3 to 7"},
		{"not yet on the same day", checkRec(RuleHarness, harness, WeekCount{Count: 6}),
			[]snapshot.Snapshot{base, checkSnap("2026-12-01", 12, "canonical"), checkSnap("2026-11-30", 12, "canonical")}, failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeNotYet, "no complete 7d window"},
		{"facet source changed", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("builtin", 12), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeUnmeasurable, "facet source changed between 2026-11-29 (canonical) and 2026-12-08 (builtin)"},
		{"small sample", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 9), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeUnmeasurable, "9 substantive sessions"},
		{"block deleted", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 12), failing(0, edit),
			Files{ClaudeMD: "# Mine\n"}, OutcomeRemoved, "no longer has its comment or its block"},
		{"only the comment survives", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 12), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", "- something else")}, OutcomeRemoved, "keeps the comment but its block is gone"},
		{"allow entry removed", allowRec, week("canonical", 12), failing(0, denied),
			Files{Allow: []string{"Bash(ls:*)"}}, OutcomeRemoved, "no longer lists"},
	}
	r2 := checkRec(RuleFriction, unverified, WeekCount{Count: 12, Rate: 0.5})
	s2 := week("canonical", 12)
	s2[1].Rates[snapshot.RateUnverifiedClaim] = 0.2
	cases = append(cases, checkCase{"rate stuck", r2, s2, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", unverified)}, OutcomeStuck, "0.5/session to 0.2/session"})
	r1 := checkRec(RuleCorrection, corr, WeekCount{Count: 2})
	s1 := week("canonical", 12)
	s1[1].UserCorrections = []snapshot.UserCorrection{{Session: "a", Quote: "use the makefile targets"}, {Session: "a", Quote: "Use the Makefile targets!"}}
	cases = append(cases, checkCase{"correction recurring once is noise", r1, s1, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", corr)}, OutcomeHolding, "2 to 1"})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Check(c.rec, c.snaps, c.fails, c.files)
			if v.Outcome != c.want || !strings.Contains(v.Reason, c.inWhy) {
				t.Fatalf("got %s (%s), want %s containing %q", v.Outcome, v.Reason, c.want, c.inWhy)
			}
		})
	}
}

func TestCheckCountsWeeksAfterApplying(t *testing.T) {
	h := harnessFixes["edit_before_read"].change
	snaps := []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, "canonical"),
		checkSnap("2026-12-15", 12, "canonical"), checkSnap("2026-12-15", 12, "canonical")}
	snaps[3].Window.Days = 30
	v := Check(checkRec(RuleHarness, h, WeekCount{Count: 6}), snaps, failing(0, failures.Failure{}), Files{ClaudeMD: mdWith("aaaaaaaaaaaa", h)})
	if v.Weeks != 2 || len(v.After) != 2 || v.After[1].Window != "2026-12-15" || !v.Present {
		t.Fatalf("got %+v", v)
	}
}

func TestActiveSkipsReverted(t *testing.T) {
	at := applyNow
	recs := []Record{
		{Action: ActionApplied, ID: "a", AppliedAt: &at},
		{Action: ActionApplied, ID: "b", AppliedAt: &at},
		{Action: ActionReverted, ID: "a", RevertedAt: &at},
		{Action: ActionApplied, ID: "c", AppliedAt: &at},
	}
	got := Active(recs)
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" {
		t.Fatalf("got %+v", got)
	}
}

func TestAppendChecksNeverRewrites(t *testing.T) {
	dir := t.TempDir()
	first := Verdict{ID: "a", Outcome: OutcomeNotYet, CheckedAt: applyNow}
	if err := AppendChecks(dir, []Verdict{first}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "coach", "checks.jsonl")
	before := get(t, path)
	if err := AppendChecks(dir, []Verdict{{ID: "a", Outcome: OutcomeStuck, CheckedAt: applyNow.AddDate(0, 0, 7)}}); err != nil {
		t.Fatal(err)
	}
	after := get(t, path)
	if !strings.HasPrefix(after, before) || strings.Count(after, "\n") != 2 {
		t.Fatalf("history rewritten:\n%s", after)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	latest, err := LatestVerdicts(dir)
	if err != nil || latest["a"].Outcome != OutcomeStuck {
		t.Fatalf("latest %+v %v", latest, err)
	}
}

func TestProposeUsesVerdicts(t *testing.T) {
	cur := snapshot.Snapshot{Window: snapshot.Window{Label: "2026-12-08", Days: 7}}
	var fs []failures.Failure
	for i := 0; i < 3; i++ {
		fs = append(fs, failures.Failure{Session: "s", Class: failures.ClassHarnessRule, Detail: "edit_before_read"},
			failures.Failure{Session: "s", Class: failures.ClassShellError, ShellSignature: "no_such_file"})
	}
	base := Propose(Input{Current: cur, Failures: fs})
	if len(base.Proposals) != 2 {
		t.Fatalf("want 2 proposals, got %+v", base.Proposals)
	}
	ids := map[string]string{}
	for _, p := range base.Proposals {
		ids[p.Rule] = p.ID
	}
	res := Propose(Input{Current: cur, Failures: fs, Verdicts: map[string]Verdict{
		ids[RuleHarness]: {ID: ids[RuleHarness], Outcome: OutcomeStuck},
		ids[RuleShell]:   {ID: ids[RuleShell], Outcome: OutcomeRemoved, Reason: "gone"},
	}})
	if len(res.Proposals) != 1 {
		t.Fatalf("stuck fix proposed again: %+v", res.Proposals)
	}
	p := res.Proposals[0]
	if p.ID != ids[RuleShell] || p.Status != StatusReapplySuggested || p.Verdict == nil || p.Verdict.Reason != "gone" {
		t.Fatalf("got %+v", p)
	}
}

func TestApplyRecordsWhatCheckMeasures(t *testing.T) {
	opt, _, reports := dirs(t)
	opt.Write, opt.Days = true, 7
	p := mdProposal("- Run the tests.")
	p.Title = "Run tests"
	if _, err := Apply([]Proposal{p}, opt); err != nil {
		t.Fatal(err)
	}
	recs, err := Records(reports)
	if err != nil || len(recs) != 1 {
		t.Fatalf("records %+v %v", recs, err)
	}
	if r := recs[0]; r.Title != "Run tests" || r.Change != "- Run the tests." || r.Days != 7 || r.Label != "2026-11-29" {
		t.Fatalf("got %+v", r)
	}
	if DaysOf("/x/proposals-30d-2026-11-29.json") != 30 || DaysOf("/x/other.json") != 0 {
		t.Fatal("DaysOf")
	}
}

func TestCheckDeniedKeyFromBackticks(t *testing.T) {
	denied := failures.Failure{Class: failures.ClassClassifierDenied, Tool: "Bash", Command: "git status -s"}
	snaps := []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, "canonical")}

	quoted := checkRec(RuleDenied, "- Prefer `git status` over the full diff.", WeekCount{Count: 6})
	v := Check(quoted, snaps, failing(1, denied), Files{ClaudeMD: mdWith("aaaaaaaaaaaa", quoted.Change)})
	if v.Outcome != OutcomeStuck || v.Reason != "6 to 1" || len(v.After) != 1 || v.After[0].Count != 1 {
		t.Fatalf("got %s (%s), after %+v", v.Outcome, v.Reason, v.After)
	}

	plain := checkRec(RuleDenied, "- Prefer git status over the full diff.", WeekCount{Count: 6})
	v = Check(plain, snaps, failing(1, denied), Files{ClaudeMD: mdWith("aaaaaaaaaaaa", plain.Change)})
	if v.Outcome != OutcomeUnmeasurable || v.Reason != "the change names no command" {
		t.Fatalf("got %s (%s)", v.Outcome, v.Reason)
	}
}

func TestWindowStartFallsBackToLabel(t *testing.T) {
	got, ok := windowStart(snapshot.Snapshot{Window: snapshot.Window{Label: "2026-12-08", Days: 7}})
	want := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if !ok || !got.Equal(want) {
		t.Fatalf("got %v %v, want %v true", got, ok, want)
	}
	if got, ok := windowStart(snapshot.Snapshot{Window: snapshot.Window{Label: "last week", Days: 7}}); ok || !got.IsZero() {
		t.Fatalf("got %v %v, want zero false", got, ok)
	}
}

func TestCheckBlockKeptButCommentGone(t *testing.T) {
	h := harnessFixes["edit_before_read"].change
	snaps := []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, "canonical")}
	rec := checkRec(RuleHarness, h, WeekCount{Count: 6})
	v := Check(rec, snaps, failing(0, failures.Failure{}), Files{ClaudeMD: "# Mine\n\n" + ManagedHeading + "\n\n" + h + "\n"})
	if v.Present || v.Outcome != OutcomeRemoved || v.Reason != "CLAUDE.md no longer has its managed comment" {
		t.Fatalf("got present=%v %s (%s)", v.Present, v.Outcome, v.Reason)
	}
}
