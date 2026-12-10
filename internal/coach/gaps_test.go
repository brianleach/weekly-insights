package coach

import (
	"reflect"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// gapSnap is a window with 12 substantive sessions, 10 with facets, and the
// given friction counts.
func gapSnap(friction map[string]int) snapshot.Snapshot {
	s := snap("2026-01-10", 12)
	s.Sessions.WithFacets = 10
	s.Friction = friction
	return s
}

func fail(session, class, detail, sig string) failures.Failure {
	return failures.Failure{Session: session, Class: class, Detail: detail, Signature: sig}
}

func keys(gs []Gap) []string {
	var out []string
	for _, g := range gs {
		out = append(out, g.Key)
	}
	return out
}

func TestGapFrictionThreshold(t *testing.T) {
	gs, _ := Gaps(gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 2}), nil, Result{})
	if len(gs) != 0 {
		t.Fatalf("2 events gapped: %v", keys(gs))
	}
	gs, notes := Gaps(gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 3}), nil, Result{})
	if len(gs) != 1 || len(notes) != 0 {
		t.Fatalf("3 events: %v %v", keys(gs), notes)
	}
	g := gs[0]
	if g.Key != "friction:wrong_approach" || g.Count != 3 || g.Sessions != 10 || g.Population != 12 ||
		g.Window != "2026-01-10" || g.Metric != (Metric{Kind: MetricFriction, Key: "wrong_approach"}) || g.Rate != 0.3 {
		t.Fatalf("gap %+v", g)
	}
	// 3 events over 40 sessions with facets is under RateFloor.
	low := gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 3})
	low.Sessions.WithFacets = 40
	if gs, _ := Gaps(low, nil, Result{}); len(gs) != 0 {
		t.Fatalf("rate under the floor gapped: %v", keys(gs))
	}
}

func TestGapExcludedFrictionNeverGaps(t *testing.T) {
	m := map[string]int{}
	for l := range noGapFriction {
		m[l] = 50
	}
	if gs, _ := Gaps(gapSnap(m), nil, Result{}); len(gs) != 0 {
		t.Fatalf("excluded labels gapped: %v", keys(gs))
	}
	for _, l := range []string{taxonomy.FrictionUnverifiedClaim, taxonomy.FrictionUnsanctionedAction,
		taxonomy.FrictionIgnoredPreference, taxonomy.FrictionExternalIssue, taxonomy.FrictionUserUnclear,
		taxonomy.FrictionOther, taxonomy.FrictionToolFailed} {
		if !noGapFriction[l] {
			t.Errorf("%s must never gap", l)
		}
	}
}

func TestGapCoveredByAProposalNeverGaps(t *testing.T) {
	cur := gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 5, taxonomy.FrictionContextLoss: 4})
	fs := []failures.Failure{fail("a", failures.ClassMCPError, "github", "x"), fail("a", failures.ClassMCPError, "github", "x"),
		fail("b", failures.ClassMCPError, "github", "x")}
	covered := Result{
		Proposals:  []Proposal{{Metric: &Metric{Kind: MetricFriction, Key: taxonomy.FrictionWrongApproach}}},
		Suppressed: []Proposal{{Metric: &Metric{Kind: MetricFailure, Class: failures.ClassMCPError, Key: "github"}}},
	}
	gs, _ := Gaps(cur, fs, covered)
	if !reflect.DeepEqual(keys(gs), []string{"friction:context_loss"}) {
		t.Fatalf("got %v", keys(gs))
	}
}

func TestGapSmallSampleStandsDown(t *testing.T) {
	cur := gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 9})
	cur.Sessions.Substantive = MinRateSessions - 1
	gs, notes := Gaps(cur, nil, Result{})
	if len(gs) != 0 || len(notes) != 1 || !strings.Contains(notes[0], "fewer than 10") {
		t.Fatalf("%v %v", keys(gs), notes)
	}
}

func TestGapFailureGroupsAndOrder(t *testing.T) {
	var fs []failures.Failure
	add := func(n int, f failures.Failure) {
		for i := 0; i < n; i++ {
			f.Session = string(rune('a' + i%2))
			fs = append(fs, f)
		}
	}
	add(3, fail("", failures.ClassHookBlocked, "/home/u/.claude/hooks/guard.sh", "blocked by guard"))
	add(2, fail("", failures.ClassHookBlocked, "other-hook", "x"))
	add(4, fail("", failures.ClassMCPError, "linear", "mcp says no"))
	add(3, fail("", failures.ClassOther, "", "weird thing N"))
	add(9, fail("", failures.ClassOther, "", ""))
	add(9, fail("", failures.ClassHarnessRule, "sleep_chain", "x"))
	add(5, fail("", failures.ClassMCPError, "", "no server"))
	cur := gapSnap(map[string]int{taxonomy.FrictionContextLoss: 3})
	gs, _ := Gaps(cur, fs, Result{})
	// Highest count first, ties by key, at most MaxGaps.
	want := []string{"failure:mcp_error:linear", "failure:hook_blocked:guard.sh", "failure:other:weird thing N"}
	if !reflect.DeepEqual(keys(gs), want) {
		t.Fatalf("got %v, want %v", keys(gs), want)
	}
	if gs[1].Sessions != 2 || gs[1].Signature != "blocked by guard" || gs[1].Count != 3 {
		t.Fatalf("hook gap %+v", gs[1])
	}
}

func TestFrictionDetailsRedactedAndPicked(t *testing.T) {
	ds := []snapshot.FrictionDetail{
		{Session: "s1", Date: "2026-01-02", Project: "/p", Detail: "Took the wrong approach to /home/u/code/app/main.go see https://example.com/x deadbeefcafe"},
		{Session: "s2", Date: "2026-01-01", Project: "/p", Detail: "unrelated detail"},
		{Session: "s3", Date: "2026-01-03", Project: "/p", Detail: "unrelated detail"},
		{Session: "s4", Date: "2026-01-01", Project: "/p", Detail: strings.Repeat("y", 400)},
		{Session: "s5", Date: "2026-01-04", Project: "/p", Detail: "another one"},
		{Session: "s6", Date: "2026-01-04", Project: "/p", Detail: "   "},
	}
	got := frictionDetails(ds, taxonomy.FrictionWrongApproach)
	if len(got) != 3 {
		t.Fatalf("got %d details: %q", len(got), got)
	}
	if got[0] != "Took the wrong approach to <path> see <url> <hash>" {
		t.Errorf("first %q", got[0])
	}
	if got[1] != "unrelated detail" || len([]rune(got[2])) != maxDetailRunes {
		t.Errorf("rest %q", got[1:])
	}
}
