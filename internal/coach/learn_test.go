package coach

import (
	"encoding/json"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The fixture's three proposals.
const (
	fixR3 = "fdcae64ef592" // No sleep chains, base 8
	fixR1 = "622f313b304a" // Recurring correction, base 6
	fixR2 = "555945ecc28e" // Verify before reporting done, base 4
)

var (
	kindR1 = Kind(RuleCorrection, TargetClaudeMD)
	kindR2 = Kind(RuleFriction, TargetClaudeMD)
	kindR3 = Kind(RuleHarness, TargetClaudeMD)
)

func dayN(d int) *time.Time {
	t := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC).AddDate(0, 0, d)
	return &t
}

func applied(id, rule string, d int) Record {
	return Record{Action: ActionApplied, ID: id, Rule: rule, Target: "/c/CLAUDE.md", AppliedAt: dayN(d)}
}

func reverted(id, rule string, d int) Record {
	return Record{Action: ActionReverted, ID: id, Rule: rule, Target: "/c/CLAUDE.md", RevertedAt: dayN(d)}
}

func checked(id, outcome string, d int) Verdict {
	return Verdict{ID: id, Outcome: outcome, CheckedAt: *dayN(d), Reason: "synthetic"}
}

// kindOnly is a history whose one kind has the given decided counts and no
// fix of the proposal's own ID.
func kindOnly(kind string, stuck, holding, regressed, removed, reverted int) *History {
	k := KindHistory{Kind: kind, Fixes: 1, Stuck: stuck, Holding: holding, Regressed: regressed, Removed: removed, Reverted: reverted}
	k.Decided = stuck + holding + regressed + removed + reverted
	return &History{Kinds: []KindHistory{k}}
}

func TestFactorPct(t *testing.T) {
	tests := []struct {
		name                                        string
		stuck, holding, regressed, removed, reverts int
		want                                        int
		state                                       string
	}{
		{"no history", 0, 0, 0, 0, 0, 100, StateThinHistory},
		{"1 decided does not move", 1, 0, 0, 0, 0, 100, StateThinHistory},
		{"1 rejection does not move", 0, 0, 0, 0, 1, 100, StateThinHistory},
		{"2 decided moves", 1, 1, 0, 0, 0, 150, StateBoosted},
		{"2 stuck", 2, 0, 0, 0, 0, 200, StateBoosted},
		{"clamped high", 5, 0, 0, 0, 0, MaxFactorPct, StateBoosted},
		{"holding is neutral", 0, 3, 0, 0, 0, 100, StateNeutral},
		{"stuck cancels rejection", 1, 0, 1, 0, 0, 100, StateNeutral},
		{"one rejection demotes at 50", 0, 1, 0, 1, 0, 50, StateDemoted},
		{"regressed counts", 0, 1, 1, 0, 0, 50, StateDemoted},
		{"clamped low", 0, 0, 0, 1, 2, MinFactorPct, StateDemoted},
		{"two rejections", 1, 0, 0, 1, 2, MinFactorPct, StateDemoted},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := kindOnly(kindR1, tt.stuck, tt.holding, tt.regressed, tt.removed, tt.reverts)
			l, sup := learn(h, "x", kindR1, 6)
			if l.FactorPct != tt.want || l.State != tt.state || sup {
				t.Errorf("factor %d state %s suppressed %v, want %d %s", l.FactorPct, l.State, sup, tt.want, tt.state)
			}
		})
	}
	// The demote boundary: 50 demotes, 100 does not, whatever the
	// constants make reachable in between.
	for f, want := range map[int]bool{DemoteAtPct: true, DemoteAtPct + 1: false, 100: false, MinFactorPct: true} {
		p := Proposal{Status: StatusNew, Learning: &Learning{State: stateOf(f)}}
		if (group(p) == 1) != want {
			t.Errorf("factor %d demoted = %v, want %v", f, group(p) == 1, want)
		}
	}
}

// stateOf mirrors learn's state for a factor that moved.
func stateOf(f int) string {
	switch {
	case f > 100:
		return StateBoosted
	case f <= DemoteAtPct:
		return StateDemoted
	}
	return StateNeutral
}

func TestLearningReasons(t *testing.T) {
	l, _ := learn(kindOnly(kindR3, 1, 1, 0, 0, 0), fixR3, kindR3, 8)
	if got := l.Line(); got != "boosted x1.5, base 8: kind R3:claude_md stuck 1, holding 1 of 2 decided" {
		t.Errorf("line %q", got)
	}
	l, _ = learn(kindOnly(kindR3, 1, 0, 0, 0, 0), fixR3, kindR3, 8)
	if got := l.Line(); got != "thin_history x1, base 8: 1 decided fix of this kind; 2 are needed before history moves the rank" {
		t.Errorf("line %q", got)
	}
	l, _ = learn(&History{}, fixR3, kindR3, 8)
	if !strings.Contains(l.Line(), "0 decided fixes of this kind") {
		t.Errorf("line %q", l.Line())
	}
	if multiplier(25) != "0.25" || multiplier(200) != "2" {
		t.Errorf("multiplier %s %s", multiplier(25), multiplier(200))
	}
}

func TestSuppression(t *testing.T) {
	tests := []struct {
		name     string
		recs     []Record
		verdicts []Verdict
		want     bool
	}{
		{"reverted twice", []Record{
			applied(fixR1, RuleCorrection, 0), reverted(fixR1, RuleCorrection, 2),
			applied(fixR1, RuleCorrection, 7), reverted(fixR1, RuleCorrection, 9),
		}, nil, true},
		{"removed once then reverted once", []Record{
			applied(fixR1, RuleCorrection, 0),
			applied(fixR1, RuleCorrection, 14), reverted(fixR1, RuleCorrection, 16),
		}, []Verdict{checked(fixR1, OutcomeRemoved, 7)}, true},
		{"reverted once", []Record{
			applied(fixR1, RuleCorrection, 0), reverted(fixR1, RuleCorrection, 2),
		}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := BuildHistory(tt.recs, tt.verdicts, nil)
			in := fixture()
			in.History = &h
			r := Propose(in)
			got := len(r.Suppressed) == 1 && r.Suppressed[0].ID == fixR1
			if got != tt.want {
				t.Fatalf("suppressed %v, want %v: %+v", got, tt.want, r.Suppressed)
			}
			for _, p := range r.Proposals {
				if p.ID == fixR1 && tt.want {
					t.Errorf("suppressed ID still proposed")
				}
			}
			if tt.want {
				l := r.Suppressed[0].Learning
				if l.State != StateSuppressed || l.FixTally.Rejections != 2 || !strings.Contains(l.Line(), "apply it by ID to override") {
					t.Errorf("learning %+v", l)
				}
			}
		})
	}
}

func TestKindSuppression(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		holding, removed, revert int
		want                     bool
	}{
		{"3 of 4 rejected", 1, 1, 2, true},
		{"2 of 4 rejected", 2, 1, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := fixture()
			in.History = kindOnly(kindR3, 0, tt.holding, 0, tt.removed, tt.revert)
			r := Propose(in)
			got := len(r.Suppressed) == 1 && r.Suppressed[0].ID == fixR3
			if got != tt.want {
				t.Fatalf("suppressed %v, want %v", got, tt.want)
			}
			if tt.want && !strings.Contains(r.Suppressed[0].Learning.Line(), "kind R3:claude_md has 3 of 4") {
				t.Errorf("reason %q", r.Suppressed[0].Learning.Line())
			}
		})
	}
	// A stuck fix keeps the kind alive whatever the rejections.
	in := fixture()
	in.History = kindOnly(kindR3, 1, 0, 0, 2, 3)
	if r := Propose(in); len(r.Suppressed) != 0 {
		t.Errorf("kind with a stuck fix suppressed")
	}
}

func TestPrecedenceReapplyAndSuppression(t *testing.T) {
	recs := []Record{applied(fixR1, RuleCorrection, 0)}
	vs := []Verdict{checked(fixR1, OutcomeRemoved, 7)}
	in := fixture()
	in.Verdicts = map[string]Verdict{fixR1: vs[0]}
	h := BuildHistory(recs, vs, nil)
	in.History = &h
	r := Propose(in)
	var p *Proposal
	for i := range r.Proposals {
		if r.Proposals[i].ID == fixR1 {
			p = &r.Proposals[i]
		}
	}
	if p == nil || p.Status != StatusReapplySuggested || p.Verdict == nil {
		t.Fatalf("first removal: %+v", r)
	}
	if !strings.Contains(p.Learning.Line(), "removed or reverted 1 time; 2 stand it down") {
		t.Errorf("no learning reason: %q", p.Learning.Line())
	}
	// The second rejection: suppressed, and not suggested again.
	recs = append(recs, applied(fixR1, RuleCorrection, 14), reverted(fixR1, RuleCorrection, 16))
	h = BuildHistory(recs, vs, nil)
	in.History = &h
	r = Propose(in)
	if len(r.Suppressed) != 1 || r.Suppressed[0].ID != fixR1 || r.Suppressed[0].Status != StatusNew || r.Suppressed[0].Verdict != nil {
		t.Fatalf("second rejection: %+v", r.Suppressed)
	}
}

func TestDemotedOrder(t *testing.T) {
	in := fixture()
	// R3 has the highest base score (8) but its kind keeps failing: demoted
	// below R1 and R2, above an already present proposal.
	in.History = &History{Kinds: []KindHistory{
		{Kind: kindR3, Fixes: 2, Holding: 2, Regressed: 1, Decided: 3},
		{Kind: kindR2, Fixes: 2, Holding: 2, Decided: 2},
	}}
	in.ClaudeMD = "- Recurring correction, follow it without being reminded: \"Use tabs\"\n"
	r := Propose(in)
	var got []string
	for _, p := range r.Proposals {
		got = append(got, p.ID)
	}
	if want := []string{fixR2, fixR3, fixR1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if r.Proposals[1].Learning.State != StateDemoted || r.Proposals[1].Score != 4 || r.Proposals[2].Status != StatusAlreadyPresent {
		t.Errorf("%+v", r.Proposals)
	}
	// Demoted sinks whatever the scores.
	ps := []Proposal{
		{ID: "a", Score: 99, Status: StatusNew, Learning: &Learning{State: StateDemoted}},
		{ID: "b", Score: 1, Status: StatusReapplySuggested, Learning: &Learning{State: StateThinHistory}},
		{ID: "c", Score: 500, Status: StatusAlreadyPresent},
	}
	rank(ps)
	if ps[0].ID != "b" || ps[1].ID != "a" || ps[2].ID != "c" {
		t.Errorf("order %v", ps)
	}
}

func TestScoreIsBaseTimesFactor(t *testing.T) {
	in := fixture()
	in.History = kindOnly(kindR1, 1, 1, 0, 0, 0)
	r := Propose(in)
	for _, p := range r.Proposals {
		if p.Learning == nil {
			t.Fatalf("%s has no learning", p.ID)
		}
		if p.Score != p.Learning.Base*p.Learning.FactorPct/100 {
			t.Errorf("%s score %d from %+v", p.ID, p.Score, p.Learning)
		}
	}
	// R1 base 6 x1.5 = 9 now outranks R3's 8.
	if r.Proposals[0].ID != fixR1 || r.Proposals[0].Score != 9 {
		t.Errorf("top %+v", r.Proposals[0])
	}
}

// TestNilHistoryUnchanged compares the result without history with the one
// recorded before learning existed.
func TestNilHistoryUnchanged(t *testing.T) {
	b, err := os.ReadFile("testdata/propose-no-history.json")
	if err != nil {
		t.Fatal(err)
	}
	var want Result
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	got := Propose(fixture())
	gotJSON, _ := json.Marshal(got)
	var round Result
	if err := json.Unmarshal(gotJSON, &round); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(round, want) {
		t.Errorf("result changed without history:\n%s", gotJSON)
	}
	if strings.Contains(string(gotJSON), "learning") || strings.Contains(string(gotJSON), "suppressed") {
		t.Errorf("learning keys without history: %s", gotJSON)
	}
	if got.Suppressed != nil {
		t.Errorf("suppressed %v", got.Suppressed)
	}
}

func TestLearningDeterministic(t *testing.T) {
	recs := []Record{
		applied(fixR1, RuleCorrection, 0), reverted(fixR1, RuleCorrection, 2),
		applied(fixR1, RuleCorrection, 7), reverted(fixR1, RuleCorrection, 9),
		applied(fixR3, RuleHarness, 0), applied("aaaaaaaaaaaa", RuleHarness, 1),
		applied(fixR2, RuleFriction, 3),
	}
	vs := []Verdict{
		checked(fixR3, OutcomeHolding, 7), checked(fixR3, OutcomeStuck, 14),
		checked("aaaaaaaaaaaa", OutcomeHolding, 14), checked(fixR2, OutcomeRegressed, 10),
	}
	proposed := map[string][]string{fixR1: {"2026-11-01", "2026-11-08"}}
	run := func(recs []Record, vs []Verdict) Result {
		h := BuildHistory(recs, vs, proposed)
		in := fixture()
		in.History = &h
		return Propose(in)
	}
	want := run(recs, vs)
	if len(want.Suppressed) != 1 || want.Proposals[0].ID != fixR3 {
		t.Fatalf("fixture result %+v", want)
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 20; i++ {
		r2 := append([]Record(nil), recs...)
		v2 := append([]Verdict(nil), vs...)
		rng.Shuffle(len(r2), func(i, j int) { r2[i], r2[j] = r2[j], r2[i] })
		rng.Shuffle(len(v2), func(i, j int) { v2[i], v2[j] = v2[j], v2[i] })
		if got := run(r2, v2); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffled history changed the result:\n%+v\n%+v", got, want)
		}
	}
}

func TestRenderLearning(t *testing.T) {
	in := fixture()
	h := BuildHistory([]Record{
		applied(fixR1, RuleCorrection, 0), reverted(fixR1, RuleCorrection, 2),
		applied(fixR1, RuleCorrection, 7), reverted(fixR1, RuleCorrection, 9),
	}, nil, nil)
	in.History = &h
	r := Propose(in)
	short := Text(r, "coach")
	if !strings.Contains(short, "1 suppressed, see --all") || strings.Contains(short, "\nsuppressed:") {
		t.Errorf("text without --all:\n%s", short)
	}
	if !strings.Contains(short, "   learned:  thin_history x1, base 8: 0 decided fixes") {
		t.Errorf("no learned line:\n%s", short)
	}
	all := TextAll(r, "coach", true)
	if !strings.Contains(all, "\nsuppressed:\n- ["+fixR1+"] R1 Recurring correction") || strings.Contains(all, "see --all") {
		t.Errorf("text with --all:\n%s", all)
	}
	page := HTML(r, "t")
	if !strings.Contains(page, `<p class="learned">learned: thin_history x1`) ||
		!strings.Contains(page, "<details><summary>1 suppressed, still applyable by ID</summary>") ||
		!strings.Contains(page, "removed or reverted 2 times") {
		t.Errorf("html:\n%s", page)
	}
	if strings.Contains(Text(Propose(fixture()), "coach"), "learned:") || strings.Contains(HTML(Propose(fixture()), "t"), "<details>") {
		t.Errorf("learning rendered without history")
	}
}
