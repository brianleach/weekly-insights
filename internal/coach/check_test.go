package coach

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
		Sessions: snapshot.Sessions{Substantive: n, WithFacets: n, FacetSource: map[string]int{src: n}},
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

// failing returns n failures of one kind for every window, all of it read.
func failing(n int, f failures.Failure) func(snapshot.Snapshot) Calls {
	return failingIn(12, n, f)
}

// failingIn is failing with read of 12 transcripts left.
func failingIn(read, n int, f failures.Failure) func(snapshot.Snapshot) Calls {
	return func(snapshot.Snapshot) Calls {
		out := make([]failures.Failure, n)
		for i := range out {
			out[i] = f
		}
		return Calls{Failures: out, Read: read, Sessions: 12}
	}
}

type checkCase struct {
	name  string
	rec   Record
	snaps []snapshot.Snapshot
	calls func(snapshot.Snapshot) Calls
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
		// R3 to R5 are counted from transcripts, whatever made the facets.
		{"harness, facet source changed", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("builtin", 12), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeStuck, "6 to 0"},
		{"allow entry, facet source changed", allowRec, week("builtin", 12), failing(7, denied),
			Files{Allow: []string{"Bash(git status:*)"}}, OutcomeRegressed, "3 to 7"},
		{"shell, facet source changed", checkRec(RuleShell, shell, WeekCount{Count: 4}), week("builtin", 12), failing(1, nofile),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", shell)}, OutcomeStuck, "4 to 1"},
		{"small sample", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 9), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", harness)}, OutcomeUnmeasurable, "9 substantive sessions"},
		{"block deleted", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 12), failing(0, edit),
			Files{ClaudeMD: "# Mine\n"}, OutcomeRemoved, "no longer has its comment or its block"},
		{"only the comment survives", checkRec(RuleHarness, harness, WeekCount{Count: 6}), week("canonical", 12), failing(0, edit),
			Files{ClaudeMD: mdWith("aaaaaaaaaaaa", "\n- something else")}, OutcomeRemoved, "keeps the comment but its block is gone"},
		{"allow entry removed", allowRec, week("canonical", 12), failing(0, denied),
			Files{Allow: []string{"Bash(ls:*)"}}, OutcomeRemoved, "no longer lists"},
	}
	r2 := checkRec(RuleFriction, unverified, WeekCount{Count: 12, Rate: 0.5})
	s2 := week("canonical", 12)
	s2[1].Rates[snapshot.RateUnverifiedClaim] = 0.2
	cases = append(cases, checkCase{"rate stuck", r2, s2, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", unverified)}, OutcomeStuck, "0.5/session to 0.2/session"})
	cases = append(cases, checkCase{"rate, facet source changed", r2, week("builtin", 12), nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", unverified)},
		OutcomeUnmeasurable, "facet source changed between 2026-11-29 (canonical) and 2026-12-08 (builtin)"})
	r1 := checkRec(RuleCorrection, corr, WeekCount{Count: 2})
	s1 := week("canonical", 12)
	s1[1].UserCorrections = []snapshot.UserCorrection{{Session: "a", Quote: "use the makefile targets"}, {Session: "a", Quote: "Use the Makefile targets!"}}
	cases = append(cases, checkCase{"correction recurring once is noise", r1, s1, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", corr)}, OutcomeHolding, "2 to 1"})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Check(c.rec, c.snaps, c.calls, c.files)
			if v.Outcome != c.want || !strings.Contains(v.Reason, c.inWhy) {
				t.Fatalf("got %s (%s), want %s containing %q", v.Outcome, v.Reason, c.want, c.inWhy)
			}
		})
	}
}

// TestCheckIncompleteWindow judges each kind of fix with all, half and none of
// the files it is measured from: no fix is called stuck or holding on a part.
func TestCheckIncompleteWindow(t *testing.T) {
	harness := harnessFixes["edit_before_read"].change
	unverified := frictionRates[0].change
	corr := `- Recurring correction, follow it without being reminded: "Use the Makefile targets."`
	drafted := "- State the approach first."
	edit := failures.Failure{Class: failures.ClassHarnessRule, Detail: "edit_before_read"}
	r3 := checkRec(RuleHarness, harness, WeekCount{Count: 5})
	r2 := checkRec(RuleFriction, unverified, WeekCount{Count: 12, Rate: 0.5})
	r1 := checkRec(RuleCorrection, corr, WeekCount{Count: 4})
	m1 := draftedRec(&frictionGap, drafted, WeekCount{Count: 12, Rate: 0.5})
	// count is the failures, sessions or, for a rate, hundredths found in the
	// sessions read.
	for _, c := range []struct {
		name        string
		rec         Record
		read, count int
		want, why   string
	}{
		{"failures full, stuck", r3, 12, 0, OutcomeStuck, "5 to 0"},
		{"failures full, regressed", r3, 12, 9, OutcomeRegressed, "5 to 9"},
		{"failures all but one, quiet", r3, 11, 0, OutcomeUnmeasurable, "window 2026-12-08: 11 of 12 transcripts read"},
		{"failures half, quiet", r3, 6, 0, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 transcripts read"},
		{"failures half, like before", r3, 6, 5, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 transcripts read"},
		{"failures half, already worse", r3, 6, 9, OutcomeRegressed, "5 to 9, 6 of 12 transcripts read"},
		{"failures none", r3, 0, 0, OutcomeUnmeasurable, "window 2026-12-08: 0 of 12 transcripts read"},
		{"corrections full", r1, 12, 0, OutcomeStuck, "4 to 0"},
		{"corrections half, quiet", r1, 6, 0, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 facets read"},
		{"corrections half, already worse", r1, 6, 9, OutcomeRegressed, "4 to 9, 6 of 12 facets read"},
		{"corrections none", r1, 0, 0, OutcomeUnmeasurable, "window 2026-12-08: 0 of 12 facets read"},
		{"rate full", r2, 12, 100, OutcomeRegressed, "0.5/session to 1/session"},
		{"rate half, quiet", r2, 6, 0, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 facets read"},
		{"rate half, worse only if the rest is too", r2, 6, 100, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 facets read"},
		{"rate half, worse whatever the rest is", r2, 6, 200, OutcomeRegressed, "0.5/session to 2/session, 6 of 12 facets read"},
		{"rate none", r2, 0, 0, OutcomeUnmeasurable, "window 2026-12-08: 0 of 12 facets read"},
		{"drafted friction full", m1, 12, 0, OutcomeStuck, "0.5/session to 0/session"},
		{"drafted friction half", m1, 6, 0, OutcomeUnmeasurable, "window 2026-12-08: 6 of 12 facets read"},
		{"drafted friction none", m1, 0, 0, OutcomeUnmeasurable, "window 2026-12-08: 0 of 12 facets read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			week := checkSnap("2026-12-08", 12, "canonical")
			transcripts, of := c.read, "transcripts"
			if c.rec.Rule != RuleHarness {
				// The files the fix is not measured from are all lost.
				transcripts, of = 0, "facets"
				week.Sessions.WithFacets, week.Sessions.FacetSource = c.read, map[string]int{"canonical": c.read}
				if c.read == 0 {
					week.Sessions.FacetSource = nil
				}
			}
			week.Rates[snapshot.RateUnverifiedClaim] = float64(c.count) / 100
			for i := 0; i < c.count; i++ {
				week.UserCorrections = append(week.UserCorrections, snapshot.UserCorrection{Session: fmt.Sprint(i), Quote: "Use the Makefile targets."})
			}
			v := Check(c.rec, []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), week},
				failingIn(transcripts, c.count, edit), Files{ClaudeMD: mdWith("aaaaaaaaaaaa", c.rec.Change)})
			if v.Outcome != c.want || v.Reason != c.why {
				t.Errorf("got %s (%s), want %s (%s)", v.Outcome, v.Reason, c.want, c.why)
			}
			var want []Incomplete
			if c.read < 12 {
				want = []Incomplete{{Window: "2026-12-08", Of: of, Read: c.read, Expected: 12}}
			}
			if !reflect.DeepEqual(v.Incomplete, want) {
				t.Errorf("incomplete %+v, want %+v", v.Incomplete, want)
			}
			b, err := json.Marshal(v)
			if err != nil || strings.Contains(string(b), `"incomplete"`) != (c.read < 12) {
				t.Errorf("%v %s", err, b)
			}
			if got := v.afterText() == "-"; got != (c.read == 0) {
				t.Errorf("after reads %q", v.afterText())
			}
		})
	}
}

// TestCheckPartOfTheFacets judges weeks with part of their facets: a verdict
// needs enough of them, and must stay the same with the rest as they were
// before the fix. One of a correction must stay the same whatever the rest hold.
func TestCheckPartOfTheFacets(t *testing.T) {
	corr := `- Recurring correction, follow it without being reminded: "Use the Makefile targets."`
	drafted := "- State the approach first."
	rate := draftedRec(&frictionGap, drafted, WeekCount{Count: 25, Rate: 0.4})
	quote := checkRec(RuleCorrection, corr, WeekCount{Count: 10})
	for _, c := range []struct {
		rec                    Record
		read, of, events, base int // base is the baseline's sessions with facets, of 25
		want                   string
	}{
		{rate, 25, 25, 1, 25, OutcomeStuck},
		{rate, 24, 25, 1, 25, OutcomeStuck},
		{rate, 20, 25, 1, 25, OutcomeStuck},
		{rate, 20, 25, 8, 25, OutcomeHolding},
		{rate, 20, 25, 12, 25, OutcomeRegressed},
		{rate, 20, 25, 16, 25, OutcomeRegressed},
		// Half is enough, and here the rest does not change it.
		{rate, 20, 40, 0, 25, OutcomeStuck},
		// 0.25 is stuck and 0.55 regressed, but with the rest at 0.4 both hold.
		{rate, 20, 40, 5, 25, OutcomeUnmeasurable},
		{rate, 20, 40, 11, 25, OutcomeUnmeasurable},
		{rate, 10, 12, 0, 25, OutcomeStuck},
		{rate, 9, 12, 0, 25, OutcomeUnmeasurable},
		{rate, 10, 21, 0, 25, OutcomeUnmeasurable},
		{rate, 10, 100, 0, 25, OutcomeUnmeasurable},
		{rate, 0, 25, 0, 25, OutcomeUnmeasurable},
		// Of 10 before, 1 is stuck with one in each session not read as well.
		{quote, 20, 25, 1, 25, OutcomeStuck},
		{quote, 20, 25, 10, 25, OutcomeUnmeasurable},
		{quote, 24, 25, 10, 25, OutcomeHolding},
		{quote, 20, 25, 16, 25, OutcomeRegressed},
		{quote, 20, 25, 5, 25, OutcomeUnmeasurable},
		{quote, 9, 12, 0, 25, OutcomeStuck},
		{quote, 9, 25, 0, 25, OutcomeUnmeasurable},
		{quote, 0, 25, 0, 25, OutcomeUnmeasurable},
	} {
		t.Run(fmt.Sprintf("%s %d of %d, %d events, %d before", c.rec.Rule, c.read, c.of, c.events, c.base), func(t *testing.T) {
			base, week := checkSnap("2026-11-29", 25, "canonical"), checkSnap("2026-12-08", c.of, "canonical")
			base.Sessions.WithFacets, week.Sessions.WithFacets = c.base, c.read
			week.Sessions.FacetSource = map[string]int{"canonical": c.read}
			week.Friction = map[string]int{frictionGap.Key: c.events}
			for i := 0; i < c.events; i++ {
				week.UserCorrections = append(week.UserCorrections, snapshot.UserCorrection{Session: fmt.Sprint(i), Quote: "Use the Makefile targets."})
			}
			v := Check(c.rec, []snapshot.Snapshot{base, week}, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", c.rec.Change)})
			if v.Outcome != c.want {
				t.Errorf("got %s (%s), want %s", v.Outcome, v.Reason, c.want)
			}
			if read := fmt.Sprintf("%d of %d facets read", c.read, c.of); strings.HasSuffix(v.Reason, read) != (c.read < c.of) {
				t.Errorf("reason %q", v.Reason)
			}
		})
	}
}

// TestCheckCorrectionNeedsAWholeBaseline: the week a correction fix was proposed
// from must have all its facets too, and once it has them they are counted.
func TestCheckCorrectionNeedsAWholeBaseline(t *testing.T) {
	corr := `- Recurring correction, follow it without being reminded: "Use the Makefile targets."`
	rec := checkRec(RuleCorrection, corr, WeekCount{Count: 4}) // seen in the half that was read
	week := func(label string, n, canonical, builtin, hits int) snapshot.Snapshot {
		s := checkSnap(label, n, "canonical")
		s.Sessions.WithFacets, s.Sessions.FacetSource = canonical+builtin, map[string]int{"canonical": canonical, "builtin": builtin}
		for i := range hits {
			s.UserCorrections = append(s.UserCorrections, snapshot.UserCorrection{Session: fmt.Sprint(i), Quote: "Use the Makefile targets."})
		}
		return s
	}
	const base, after = "2026-11-29", "2026-12-08"
	for name, c := range map[string]struct {
		base, after snapshot.Snapshot
		want, why   string
		needs       string
	}{
		"half before, all after":        {week(base, 24, 12, 0, 4), week(after, 24, 24, 0, 8), OutcomeUnmeasurable, "window 2026-11-29: 12 of 24 facets read", base},
		"half before, none seen after":  {week(base, 24, 12, 0, 4), week(after, 24, 24, 0, 0), OutcomeUnmeasurable, "window 2026-11-29: 12 of 24 facets read", base},
		"the rest from /insights":       {week(base, 24, 12, 12, 4), week(after, 24, 24, 0, 8), OutcomeUnmeasurable, "window 2026-11-29: 12 of 24 facets read", base},
		"half of both":                  {week(base, 24, 12, 0, 4), week(after, 24, 12, 0, 4), OutcomeUnmeasurable, "window 2026-11-29: 12 of 24 facets read", base},
		"filled by now":                 {week(base, 24, 24, 0, 8), week(after, 24, 24, 0, 8), OutcomeHolding, "8 to 8, within the noise floor", ""},
		"filled by now, half after":     {week(base, 24, 24, 0, 8), week(after, 24, 12, 0, 4), OutcomeUnmeasurable, "window 2026-12-08: 12 of 24 facets read", after},
		"filled, all from /insights":    {week(base, 24, 24, 0, 8), week(after, 24, 0, 24, 0), OutcomeUnmeasurable, "window 2026-12-08: 0 of 24 facets read", after},
		"too few sessions, half before": {week(base, 9, 5, 0, 4), week(after, 24, 24, 0, 8), OutcomeUnmeasurable, "window 2026-11-29 has 9 substantive sessions, fewer than 10", ""},
		"half before, too few after":    {week(base, 24, 12, 0, 4), week(after, 9, 9, 0, 8), OutcomeUnmeasurable, "window 2026-12-08 has 9 substantive sessions, fewer than 10", ""},
	} {
		v := Check(rec, []snapshot.Snapshot{c.base, c.after}, nil, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", corr)})
		if v.Outcome != c.want || v.Reason != c.why || v.NeedsFacets.Label != c.needs {
			t.Errorf("%s: got %s (%s), needs %q", name, v.Outcome, v.Reason, v.NeedsFacets.Label)
		}
	}
}

// TestCheckLostWeekBeforeAWholeOne judges on the latest window, whatever is
// gone from an earlier one.
func TestCheckLostWeekBeforeAWholeOne(t *testing.T) {
	h := harnessFixes["edit_before_read"].change
	snaps := []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, "canonical"), checkSnap("2026-12-15", 12, "canonical")}
	v := Check(checkRec(RuleHarness, h, WeekCount{Count: 6}), snaps, func(s snapshot.Snapshot) Calls {
		if s.Window.Label == "2026-12-08" {
			return Calls{Sessions: 12}
		}
		return Calls{Read: 12, Sessions: 12}
	}, Files{ClaudeMD: mdWith("aaaaaaaaaaaa", h)})
	if v.Outcome != OutcomeStuck || v.Reason != "6 to 0" || len(v.Incomplete) != 1 || v.Incomplete[0].Window != "2026-12-08" || v.afterText() != "-,0" {
		t.Fatalf("after %q, %+v", v.afterText(), v)
	}
}

// TestLatestVerdictsKeepAMeasuredOne: an unmeasurable line does not hide what
// an earlier one measured for the same apply. It hides one for another apply,
// and a removed one, since the fix was put back.
func TestLatestVerdictsKeepAMeasuredOne(t *testing.T) {
	line := func(outcome string, apply, checked int) Verdict {
		return Verdict{ID: "a", Outcome: outcome, AppliedAt: applyNow.AddDate(0, 0, apply), CheckedAt: applyNow.AddDate(0, 0, checked)}
	}
	for _, c := range []struct {
		name string
		vs   []Verdict
		want int // index of the latest
	}{
		{"measured, then twice unmeasurable", []Verdict{line(OutcomeRegressed, 0, 7), line(OutcomeUnmeasurable, 0, 14), line(OutcomeUnmeasurable, 0, 21)}, 0},
		{"measured again", []Verdict{line(OutcomeRegressed, 0, 7), line(OutcomeUnmeasurable, 0, 14), line(OutcomeStuck, 0, 21)}, 2},
		{"removed, then put back", []Verdict{line(OutcomeRemoved, 0, 7), line(OutcomeUnmeasurable, 0, 14)}, 1},
		{"measured, removed, then put back", []Verdict{line(OutcomeRegressed, 0, 7), line(OutcomeRemoved, 0, 14), line(OutcomeUnmeasurable, 0, 21)}, 0},
		{"nothing measured", []Verdict{line(OutcomeNotYet, 0, 1), line(OutcomeUnmeasurable, 0, 7)}, 1},
		{"not yet, after one", []Verdict{line(OutcomeRegressed, 0, 7), line(OutcomeNotYet, 0, 8)}, 1},
		{"applied again", []Verdict{line(OutcomeRegressed, 0, 7), line(OutcomeUnmeasurable, 8, 15)}, 1},
	} {
		dir := t.TempDir()
		if err := AppendChecks(dir, c.vs); err != nil {
			t.Fatal(err)
		}
		if err := AppendProjectChecks(dir, "/work/demo", c.vs); err != nil {
			t.Fatal(err)
		}
		global, err := LatestVerdicts(dir)
		if err != nil {
			t.Fatal(err)
		}
		project, err := LatestProjectVerdicts(dir, "/work/demo")
		if err != nil {
			t.Fatal(err)
		}
		if !global["a"].CheckedAt.Equal(c.vs[c.want].CheckedAt) || !project["a"].CheckedAt.Equal(c.vs[c.want].CheckedAt) {
			t.Errorf("%s: global %+v, project %+v", c.name, global["a"], project["a"])
		}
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

// TestSavedWindowUnknownSignature: a saved week cannot stand in for an R3 or R5
// record whose change matches no known failure signature, though it still
// carries the project's sessions and transcripts read.
func TestSavedWindowUnknownSignature(t *testing.T) {
	rec := checkRec(RuleShell, "- Something nobody ever wrote.", WeekCount{Count: 4})
	counts := snapshot.ProjectCounts{Sessions: 12, TranscriptsRead: 9, FacetSource: map[string]int{"canonical": 7}}
	s, calls, ok := SavedWindow(rec, checkSnap("2026-12-08", 3, "builtin"), counts)
	if ok {
		t.Fatalf("ok = true for an unknown signature")
	}
	if s.Sessions.Substantive != 12 || s.Sessions.WithFacets != 7 || calls.Read != 9 || calls.Sessions != 12 || len(calls.Failures) != 0 {
		t.Fatalf("got sessions %+v, calls %+v", s.Sessions, calls)
	}
}
