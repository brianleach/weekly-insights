package coach

import (
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// day is 09:00 UTC on a 2026 date.
func day(d string) time.Time {
	t, err := time.Parse("2006-01-02", d)
	if err != nil {
		panic(err)
	}
	return t.Add(9 * time.Hour)
}

func applyRec(id, rule, target, label, at string) Record {
	t := day(at)
	path := "/c/CLAUDE.md"
	if target == TargetSettingsAllow {
		path = "/c/settings.json"
	}
	return Record{Action: ActionApplied, ID: id, Rule: rule, Target: path, AppliedAt: &t, Label: label, Days: 7, Title: "title " + id}
}

func revertRec(id, rule, at string) Record {
	t := day(at)
	return Record{Action: ActionReverted, ID: id, Rule: rule, Target: "/c/CLAUDE.md", RevertedAt: &t}
}

func verdictAt(id, outcome, at string) Verdict {
	return Verdict{ID: id, Outcome: outcome, CheckedAt: day(at), Reason: "r " + at}
}

// TestUnmeasurableNeverCounts: a week that could not be measured leaves the
// history and the learned factor as the last measured verdict made them. Latest
// still is the newest line. A removed fix that is judged again was put back.
func TestUnmeasurableNeverCounts(t *testing.T) {
	at := day("2026-11-01")
	recs := []Record{{Action: ActionApplied, ID: "a", Rule: RuleHarness, Target: "/c/CLAUDE.md", AppliedAt: &at}}
	for _, measured := range []string{OutcomeStuck, OutcomeHolding, OutcomeRegressed} {
		before := []Verdict{verdictAt("a", measured, "2026-11-09")}
		lost := append(before[:1:1], verdictAt("a", OutcomeUnmeasurable, "2026-11-16"), verdictAt("a", OutcomeUnmeasurable, "2026-11-23"))
		want, got := BuildHistory(recs, before, nil), BuildHistory(recs, lost, nil)
		if !reflect.DeepEqual(got.Kinds, want.Kinds) || !reflect.DeepEqual(got.Fixes[0].Episodes, want.Fixes[0].Episodes) {
			t.Errorf("%s: %+v, want %+v", measured, got, want)
		}
		if got.Fixes[0].Latest.Outcome != OutcomeUnmeasurable {
			t.Errorf("%s: latest %+v", measured, got.Fixes[0].Latest)
		}
		slices.Reverse(lost)
		if again := BuildHistory(recs, lost, nil); !reflect.DeepEqual(again, got) {
			t.Errorf("%s: the order of the verdicts matters", measured)
		}
	}
	lost := verdictAt("a", OutcomeUnmeasurable, "2026-11-23")
	for _, c := range []struct {
		name string
		vs   []Verdict
		want string
	}{
		{"the later of two, whatever order they are read in", []Verdict{verdictAt("a", OutcomeRegressed, "2026-11-16"), verdictAt("a", OutcomeStuck, "2026-11-09"), lost}, OutcomeRegressed},
		{"removed, then put back", []Verdict{verdictAt("a", OutcomeRemoved, "2026-11-16"), lost}, OutcomeUnmeasurable},
		{"measured, removed, then put back", []Verdict{verdictAt("a", OutcomeStuck, "2026-11-09"), verdictAt("a", OutcomeRemoved, "2026-11-16"), lost}, OutcomeStuck},
	} {
		if got := outcomes(BuildHistory(recs, c.vs, nil).Fixes[0]); got[0] != c.want {
			t.Errorf("%s: got %v, want %s", c.name, got, c.want)
		}
	}
	notYet := []Verdict{verdictAt("a", OutcomeStuck, "2026-11-09"), verdictAt("a", OutcomeNotYet, "2026-11-10")}
	if got := outcomes(BuildHistory(recs, notYet, nil).Fixes[0]); got[0] != OutcomeNotYet {
		t.Errorf("only an unmeasurable verdict is passed over, got %v", got)
	}
	h := BuildHistory(recs, []Verdict{verdictAt("a", OutcomeUnmeasurable, "2026-11-09")}, nil)
	if k := h.Kinds[0]; k.Unmeasurable != 1 || k.Decided != 0 {
		t.Errorf("never measured: %+v", k)
	}
}

func outcomes(f FixHistory) []string {
	var out []string
	for _, e := range f.Episodes {
		out = append(out, e.Outcome)
	}
	return out
}

func TestHistoryEpisodes(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	cases := []struct {
		name string
		recs []Record
		vs   []Verdict
		want []string
	}{
		{"apply then revert, no verdict", []Record{
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
			revertRec(id, RuleHarness, "2026-11-05"),
		}, nil, []string{OutcomeReverted}},
		{"three holding then stuck count once", []Record{
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		}, []Verdict{
			verdictAt(id, OutcomeHolding, "2026-11-09"), verdictAt(id, OutcomeHolding, "2026-11-16"),
			verdictAt(id, OutcomeHolding, "2026-11-23"), verdictAt(id, OutcomeStuck, "2026-11-30"),
		}, []string{OutcomeStuck}},
		{"apply, revert, apply again", []Record{
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
			revertRec(id, RuleHarness, "2026-11-05"),
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-15", "2026-11-16"),
		}, []Verdict{verdictAt(id, OutcomeHolding, "2026-11-23")}, []string{OutcomeReverted, OutcomeHolding}},
		{"verdict before applied_at is not attributed", []Record{
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-15", "2026-11-16"),
		}, []Verdict{verdictAt(id, OutcomeRegressed, "2026-11-09")}, []string{OutcomeUnchecked}},
		{"apply closed by a reapply keeps its own verdict", []Record{
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-15", "2026-11-16"),
		}, []Verdict{verdictAt(id, OutcomeRemoved, "2026-11-09"), verdictAt(id, OutcomeNotYet, "2026-11-16")},
			[]string{OutcomeRemoved, OutcomeNotYet}},
		{"revert with nothing open and apply without time are ignored", []Record{
			revertRec(id, RuleHarness, "2026-11-01"),
			{Action: ActionApplied, ID: id, Rule: RuleHarness, Target: "/c/CLAUDE.md"},
			applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-15", "2026-11-16"),
		}, nil, []string{OutcomeUnchecked}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := BuildHistory(c.recs, c.vs, nil)
			f, ok := h.ByID(id)
			if !ok {
				t.Fatalf("no fix %s in %+v", id, h)
			}
			if got := outcomes(f); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("outcomes %v, want %v", got, c.want)
			}
			n := 0
			for _, v := range f.Outcomes {
				n += v
			}
			if n != len(c.want) {
				t.Fatalf("Outcomes sum %d, want %d: %v", n, len(c.want), f.Outcomes)
			}
		})
	}
}

func TestHistoryEpisodeDetail(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	h := BuildHistory([]Record{
		applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		revertRec(id, RuleHarness, "2026-11-05"),
	}, []Verdict{verdictAt(id, OutcomeHolding, "2026-11-04")}, nil)
	f, _ := h.ByID(id)
	e := f.Episodes[0]
	if e.ClosedAt == nil || !e.ClosedAt.Equal(day("2026-11-05")) || e.Verdict != nil || e.Label != "2026-11-01" {
		t.Fatalf("episode %+v", e)
	}
	if f.Latest == nil || f.Latest.Outcome != OutcomeHolding {
		t.Fatalf("Latest %+v", f.Latest)
	}
	if f.Title != "title "+id || f.Rule != RuleHarness || f.Kind != "R3:claude_md" {
		t.Fatalf("fix %+v", f)
	}
}

func TestHistoryKinds(t *testing.T) {
	recs := []Record{
		applyRec("r1aaaaaaaaaa", RuleCorrection, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		applyRec("r1bbbbbbbbbb", RuleCorrection, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		applyRec("r3aaaaaaaaaa", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		applyRec("r3bbbbbbbbbb", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		revertRec("r3bbbbbbbbbb", RuleHarness, "2026-11-03"),
		applyRec("r4allowaaaaa", RuleDenied, TargetSettingsAllow, "2026-11-01", "2026-11-02"),
		applyRec("r4noteaaaaaa", RuleDenied, TargetClaudeMD, "2026-11-01", "2026-11-02"),
	}
	vs := []Verdict{
		verdictAt("r1aaaaaaaaaa", OutcomeStuck, "2026-11-09"),
		verdictAt("r1bbbbbbbbbb", OutcomeHolding, "2026-11-09"),
		verdictAt("r3aaaaaaaaaa", OutcomeNotYet, "2026-11-09"),
		verdictAt("r4allowaaaaa", OutcomeRegressed, "2026-11-09"),
		verdictAt("r4noteaaaaaa", OutcomeUnmeasurable, "2026-11-09"),
	}
	h := BuildHistory(recs, vs, nil)
	want := []KindHistory{
		{Kind: "R1:claude_md", Fixes: 2, Stuck: 1, Holding: 1, Decided: 2},
		{Kind: "R3:claude_md", Fixes: 2, Reverted: 1, NotYet: 1, Decided: 1},
		{Kind: "R4:claude_md", Fixes: 1, Unmeasurable: 1},
		{Kind: "R4:settings_allow", Fixes: 1, Regressed: 1, Decided: 1},
	}
	if !reflect.DeepEqual(h.Kinds, want) {
		t.Fatalf("kinds\n got %+v\nwant %+v", h.Kinds, want)
	}
	var ids []string
	for _, f := range h.Fixes {
		ids = append(ids, f.ID)
	}
	if want := []string{"r1aaaaaaaaaa", "r1bbbbbbbbbb", "r3aaaaaaaaaa", "r3bbbbbbbbbb", "r4noteaaaaaa", "r4allowaaaaa"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("fix order %v, want %v", ids, want)
	}
	if k, ok := h.ByKind("R4:settings_allow"); !ok || k.Regressed != 1 {
		t.Fatalf("ByKind %+v %v", k, ok)
	}
	if _, ok := h.ByKind("R9:none"); ok {
		t.Fatal("ByKind found an unknown kind")
	}
	if _, ok := h.ByID("nope"); ok {
		t.Fatal("ByID found an unknown ID")
	}
	if Kind(RuleDenied, TargetSettingsAllow) == Kind(RuleDenied, TargetClaudeMD) {
		t.Fatal("R4 allow and note share a kind")
	}
}

func TestHistoryDeterministic(t *testing.T) {
	recs := []Record{
		applyRec("aaaaaaaaaaaa", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		revertRec("aaaaaaaaaaaa", RuleHarness, "2026-11-05"),
		applyRec("aaaaaaaaaaaa", RuleHarness, TargetClaudeMD, "2026-11-15", "2026-11-16"),
		applyRec("bbbbbbbbbbbb", RuleCorrection, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		applyRec("cccccccccccc", RuleDenied, TargetSettingsAllow, "2026-11-08", "2026-11-09"),
		revertRec("cccccccccccc", RuleDenied, "2026-11-20"),
	}
	vs := []Verdict{
		verdictAt("aaaaaaaaaaaa", OutcomeHolding, "2026-11-23"),
		verdictAt("aaaaaaaaaaaa", OutcomeHolding, "2026-11-30"),
		verdictAt("aaaaaaaaaaaa", OutcomeStuck, "2026-12-07"),
		verdictAt("bbbbbbbbbbbb", OutcomeRegressed, "2026-11-09"),
		verdictAt("bbbbbbbbbbbb", OutcomeRegressed, "2026-11-09"),
		verdictAt("cccccccccccc", OutcomeNotYet, "2026-11-16"),
	}
	proposed := map[string][]string{
		"aaaaaaaaaaaa": {"2026-11-08", "2026-10-25", "2026-11-01", "2026-11-08"},
		"cccccccccccc": {"2026-12-06", "2026-11-08", "2026-11-29"},
		"dddddddddddd": {"2026-11-29"},
	}
	want := BuildHistory(recs, vs, proposed)
	r := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 50; i++ {
		rs := append([]Record(nil), recs...)
		r.Shuffle(len(rs), func(i, j int) { rs[i], rs[j] = rs[j], rs[i] })
		v := append([]Verdict(nil), vs...)
		r.Shuffle(len(v), func(i, j int) { v[i], v[j] = v[j], v[i] })
		p := map[string][]string{}
		for k, ls := range proposed {
			ls = append([]string(nil), ls...)
			r.Shuffle(len(ls), func(i, j int) { ls[i], ls[j] = ls[j], ls[i] })
			p[k] = ls
		}
		if got := BuildHistory(rs, v, p); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffle %d changed the history\n got %+v\nwant %+v", i, got, want)
		}
	}
	a, _ := want.ByID("aaaaaaaaaaaa")
	if got := outcomes(a); !reflect.DeepEqual(got, []string{OutcomeReverted, OutcomeStuck}) {
		t.Fatalf("aaaa outcomes %v", got)
	}
	if !reflect.DeepEqual(a.WeeksProposed, []string{"2026-10-25", "2026-11-01", "2026-11-08"}) {
		t.Fatalf("WeeksProposed %v", a.WeeksProposed)
	}
}

func TestHistoryWeeksIgnored(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	// Open from the 2026-11-08 window until the revert on 2026-11-20, then
	// again from 2026-12-06.
	recs := []Record{
		applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-08", "2026-11-09"),
		revertRec(id, RuleHarness, "2026-11-20"),
		applyRec(id, RuleHarness, TargetClaudeMD, "", "2026-12-06"),
	}
	proposed := map[string][]string{id: {
		"2026-11-01", // before the first apply: ignored
		"2026-11-08", // the window it was applied from: open
		"2026-11-15", // open
		"2026-11-29", // reverted on 2026-11-20: ignored
		"2026-12-06", // applied that day, no label: open
	}}
	f, _ := BuildHistory(recs, nil, proposed).ByID(id)
	if f.WeeksIgnored != 2 || len(f.WeeksProposed) != 5 {
		t.Fatalf("WeeksIgnored %d of %v, want 2 of 5", f.WeeksIgnored, f.WeeksProposed)
	}
	none, _ := BuildHistory(recs, nil, nil).ByID(id)
	if none.WeeksIgnored != 0 || none.WeeksProposed == nil || len(none.WeeksProposed) != 0 {
		t.Fatalf("no proposals: %+v", none)
	}
}

func TestHistoryEmpty(t *testing.T) {
	h := BuildHistory(nil, []Verdict{verdictAt("orphan", OutcomeStuck, "2026-11-09")}, map[string][]string{"x": {"2026-11-01"}})
	if len(h.Fixes) != 0 || len(h.Kinds) != 0 || h.Fixes == nil || h.Kinds == nil {
		t.Fatalf("history %+v", h)
	}
	if got := HistoryText(h); got != "no applied fixes yet\n" {
		t.Fatalf("text %q", got)
	}
}

func TestHistoryText(t *testing.T) {
	recs := []Record{
		applyRec("aaaaaaaaaaaa", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		{Action: ActionApplied, ID: "bbbbbbbbbbbb", Rule: RuleDenied, Target: "/c/settings.json", AppliedAt: func() *time.Time { t := day("2026-11-02"); return &t }()},
	}
	got := HistoryText(BuildHistory(recs, []Verdict{verdictAt("aaaaaaaaaaaa", OutcomeStuck, "2026-11-09")}, nil))
	for _, want := range []string{
		"KIND", "OTHER", "R3:claude_md", "R4:settings_allow",
		"LAST OUTCOME", "WEEKS IGNORED", "title aaaaaaaaaaaa", "stuck", "unchecked",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("text lacks %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "bbbbbbbbbbbb  R4    -") {
		t.Fatalf("an untitled fix should print -:\n%s", got)
	}
}

func writeCoach(t *testing.T, dir, name, s string) {
	t.Helper()
	c := filepath.Join(dir, "coach")
	if err := os.MkdirAll(c, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c, name), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAllVerdicts(t *testing.T) {
	dir := t.TempDir()
	vs, err := AllVerdicts(dir)
	if err != nil || len(vs) != 0 {
		t.Fatalf("missing file: %v %v", vs, err)
	}
	var lines []string
	for _, v := range []Verdict{verdictAt("a", OutcomeHolding, "2026-11-09"), verdictAt("a", OutcomeStuck, "2026-11-16"), verdictAt("b", OutcomeNotYet, "2026-11-16")} {
		b, _ := json.Marshal(v)
		lines = append(lines, string(b))
	}
	writeCoach(t, dir, "checks.jsonl", strings.Join(lines, "\n")+"\n\n")
	vs, err = AllVerdicts(dir)
	if err != nil || len(vs) != 3 || vs[0].Outcome != OutcomeHolding || vs[1].Outcome != OutcomeStuck {
		t.Fatalf("got %+v %v", vs, err)
	}
	writeCoach(t, dir, "checks.jsonl", "{not json\n")
	if _, err := AllVerdicts(dir); err == nil || !strings.Contains(err.Error(), "checks.jsonl") {
		t.Fatalf("bad line: %v", err)
	}
	if _, err := LatestVerdicts(dir); err == nil {
		t.Fatal("LatestVerdicts should pass the error on")
	}
	if err := os.Chmod(filepath.Join(dir, "coach", "checks.jsonl"), 0o000); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		if _, err := AllVerdicts(dir); err == nil {
			t.Fatal("an unreadable file should be an error")
		}
	}
}

func TestProposedWeeks(t *testing.T) {
	dir := t.TempDir()
	got, err := ProposedWeeks(dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("no files: %v %v", got, err)
	}
	res := func(ps ...Proposal) string {
		b, _ := json.Marshal(Result{Proposals: ps})
		return string(b)
	}
	writeCoach(t, dir, "proposals-7d-2026-11-08.json", res(
		Proposal{ID: "a", Status: StatusNew}, Proposal{ID: "b", Status: StatusAlreadyPresent}))
	writeCoach(t, dir, "proposals-30d-2026-11-08.json", res(Proposal{ID: "a", Status: StatusNew}))
	writeCoach(t, dir, "proposals-7d-2026-11-01.json", res(
		Proposal{ID: "a", Status: StatusReapplySuggested}, Proposal{ID: "b", Status: StatusNew}))
	writeCoach(t, dir, "proposals-latest.json", "not json and not read")
	got, err = ProposedWeeks(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"a": {"2026-11-01", "2026-11-08"}, "b": {"2026-11-01"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	writeCoach(t, dir, "proposals-7d-2026-11-15.json", "{broken")
	if _, err := ProposedWeeks(dir); err == nil {
		t.Fatal("a broken proposals file should be an error")
	}
}

func TestHistoryTieBreaksApplyBeforeRevert(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	at := day("2026-11-09")
	app := Record{Action: ActionApplied, ID: id, Rule: RuleHarness, Target: "/c/CLAUDE.md", AppliedAt: &at, Label: "2026-11-08", Title: "title " + id}
	rev := Record{Action: ActionReverted, ID: id, Rule: RuleHarness, Target: "/c/CLAUDE.md", RevertedAt: &at}
	// At the same instant the apply sorts first, whatever order it was read in,
	// so the revert closes it.
	for _, rs := range [][]Record{{app, rev}, {rev, app}} {
		f, ok := BuildHistory(rs, nil, nil).ByID(id)
		if !ok {
			t.Fatalf("no fix %s", id)
		}
		if got := outcomes(f); !reflect.DeepEqual(got, []string{OutcomeReverted}) {
			t.Fatalf("outcomes %v for %v, want [%s]", got, rs, OutcomeReverted)
		}
	}
}

func TestHistoryTieBreaksAppliesByLabelThenSHA(t *testing.T) {
	const id = "bbbbbbbbbbbb"
	at := day("2026-11-09")
	mk := func(label, sha, title string) Record {
		ts := at
		return Record{Action: ActionApplied, ID: id, Rule: RuleHarness, Target: "/c/CLAUDE.md", AppliedAt: &ts, Label: label, SHA256: sha, Title: title}
	}
	f, _ := BuildHistory([]Record{mk("2026-11-08", "bb", "second"), mk("2026-11-01", "aa", "first")}, nil, nil).ByID(id)
	var labels []string
	for _, e := range f.Episodes {
		labels = append(labels, e.Label)
	}
	if !reflect.DeepEqual(labels, []string{"2026-11-01", "2026-11-08"}) {
		t.Fatalf("episode labels %v, want [2026-11-01 2026-11-08]", labels)
	}
	// Same time and label: the SHA256 orders them, so the later SHA's title wins.
	f, _ = BuildHistory([]Record{mk("2026-11-08", "bb", "second"), mk("2026-11-08", "aa", "first")}, nil, nil).ByID(id)
	if f.Title != "second" {
		t.Fatalf("Title %q, want %q", f.Title, "second")
	}
}

func TestHistoryLatestVerdictTieBreakByOutcome(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	recs := []Record{applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")}
	// Two verdicts checked at the same instant with the same reason: the
	// outcome breaks the tie, whatever order they are read in.
	for _, vs := range [][]Verdict{
		{verdictAt(id, OutcomeHolding, "2026-11-09"), verdictAt(id, OutcomeStuck, "2026-11-09")},
		{verdictAt(id, OutcomeStuck, "2026-11-09"), verdictAt(id, OutcomeHolding, "2026-11-09")},
	} {
		f, ok := BuildHistory(recs, vs, nil).ByID(id)
		if !ok {
			t.Fatalf("no fix %s", id)
		}
		if f.Latest == nil || f.Latest.Outcome != OutcomeStuck {
			t.Fatalf("Latest %+v for %+v, want outcome %q", f.Latest, vs, OutcomeStuck)
		}
		if got := outcomes(f); !reflect.DeepEqual(got, []string{OutcomeStuck}) {
			t.Fatalf("outcomes %v for %+v, want [%s]", got, vs, OutcomeStuck)
		}
	}
}

func TestHistoryKindFromRevertOnlyRecord(t *testing.T) {
	const id = "aaaaaaaaaaaa"
	at := day("2026-11-05")
	h := BuildHistory([]Record{
		{Action: ActionReverted, ID: id, Rule: RuleDenied, Target: "/c/settings.json", RevertedAt: &at},
	}, nil, nil)
	f, ok := h.ByID(id)
	if !ok {
		t.Fatalf("no fix %s in %+v", id, h)
	}
	if f.Kind != "R4:settings_allow" {
		t.Fatalf("Kind %q, want R4:settings_allow", f.Kind)
	}
	if len(f.Episodes) != 0 {
		t.Fatalf("episodes %+v, want none", f.Episodes)
	}
	if k, ok := h.ByKind("R4:settings_allow"); !ok || k.Fixes != 1 {
		t.Fatalf("ByKind %+v %v", k, ok)
	}
}

// TestHistoryProjectKind files a project's CLAUDE.md under the target its
// proposals carry, not under the global file of the same name.
func TestHistoryProjectKind(t *testing.T) {
	inProject := func(r Record) Record {
		r.Project = "/work/demo-app"
		return r
	}
	h := BuildHistory([]Record{
		inProject(applyRec("aaaaaaaaaaaa", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")),
		inProject(revertRec("bbbbbbbbbbbb", RuleHarness, "2026-11-05")),
		applyRec("cccccccccccc", RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
	}, nil, nil)
	for id, want := range map[string]string{
		"aaaaaaaaaaaa": "R3:project_claude_md",
		"bbbbbbbbbbbb": "R3:project_claude_md",
		"cccccccccccc": "R3:claude_md",
	} {
		if f, _ := h.ByID(id); f.Kind != want {
			t.Errorf("%s: kind %q, want %q", id, f.Kind, want)
		}
	}
}

// TestProjectProposedWeeks reads one project's files: neither the global ones
// nor another project's, and the global reader does not see them.
func TestProjectProposedWeeks(t *testing.T) {
	dir := t.TempDir()
	const project = "/work/demo-app"
	put := func(sub, label, id string) {
		t.Helper()
		b, _ := json.Marshal(Result{Proposals: []Proposal{{ID: id, Status: StatusNew}}})
		path := filepath.Join(dir, "coach", sub)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "proposals-7d-"+label+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join("projects", ProjectKey(project)), "2026-11-08", "a")
	put(filepath.Join("projects", ProjectKey("/work/other")), "2026-11-08", "b")
	put("", "2026-11-01", "c")
	got, err := ProjectProposedWeeks(dir, project)
	if want := map[string][]string{"a": {"2026-11-08"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("project weeks %v, %v, want %v", got, err, want)
	}
	got, err = ProposedWeeks(dir)
	if want := map[string][]string{"c": {"2026-11-01"}}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("global weeks %v, %v, want %v", got, err, want)
	}
	if _, err := ProjectProposedWeeks(dir, ""); err == nil || err.Error() != "project is empty" {
		t.Errorf("no project: %v", err)
	}
}

// TestRecordedProjects names each project once, a reverted one included, and
// no global fix.
func TestRecordedProjects(t *testing.T) {
	dir := t.TempDir()
	if got, err := RecordedProjects(dir); err != nil || len(got) != 0 {
		t.Errorf("no file: %v, %v", got, err)
	}
	in := func(project string, r Record) Record {
		r.Project = project
		return r
	}
	const id = "aaaaaaaaaaaa"
	for _, r := range []Record{
		in("/work/b", applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")),
		in("/work/b", revertRec(id, RuleHarness, "2026-11-03")),
		applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02"),
		in("/work/a", applyRec(id, RuleHarness, TargetClaudeMD, "2026-11-01", "2026-11-02")),
	} {
		if err := appendRecord(dir, appliedFile, r); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := RecordedProjects(dir); err != nil || !reflect.DeepEqual(got, []string{"/work/a", "/work/b"}) {
		t.Errorf("projects %v, %v", got, err)
	}
	if _, err := RecordedProjects(""); err == nil {
		t.Error("no reports directory was read as no projects")
	}
}

// projectHistoryOf is a project with one fix per kind and outcome list.
func projectHistoryOf(project string, kinds map[string][]string) ProjectHistory {
	h := History{}
	for _, kind := range sortedKeys(kinds) {
		f := FixHistory{ID: "id-" + kind, Kind: kind, Title: "title", Outcomes: map[string]int{}}
		for _, o := range kinds[kind] {
			f.Episodes = append(f.Episodes, Episode{Outcome: o})
			f.Outcomes[o]++
		}
		k := KindHistory{Kind: kind}
		k.add(f)
		h.Fixes, h.Kinds = append(h.Fixes, f), append(h.Kinds, k)
	}
	return ProjectHistory{Project: project, Found: true, History: &h}
}

// TestBuildProjectsHistory orders projects by whether a fix is rejected now,
// then by path, and kinds by decided outcomes, then by name.
func TestBuildProjectsHistory(t *testing.T) {
	in := []ProjectHistory{
		projectHistoryOf("/f", map[string][]string{"b": {OutcomeRemoved}}),
		projectHistoryOf("/c", map[string][]string{"b": {OutcomeRegressed, OutcomeStuck}}),
		projectHistoryOf("/e", map[string][]string{"a": {OutcomeRegressed}}),
		{Project: "/b", Error: "broken"},
		projectHistoryOf("/d", map[string][]string{"a": {OutcomeReverted}}),
		projectHistoryOf("/a", map[string][]string{"z": {OutcomeHolding, OutcomeHolding, OutcomeHolding, OutcomeHolding},
			"a": {OutcomeNotYet, OutcomeUnmeasurable, OutcomeUnchecked, OutcomeStuck}}),
	}
	h := BuildProjectsHistory(in)
	var projects, kinds []string
	for _, p := range h.Projects {
		projects = append(projects, p.Project)
	}
	for _, k := range h.Kinds {
		kinds = append(kinds, k.Kind)
	}
	if got := strings.Join(projects, " "); got != "/d /e /f /a /b /c" {
		t.Errorf("projects %s", got)
	}
	if got := strings.Join(kinds, " "); got != "z a b" {
		t.Errorf("kinds %s", got)
	}
	want := KindAcross{KindHistory: KindHistory{Kind: "a", Fixes: 3, Stuck: 1, Regressed: 1, Reverted: 1,
		Unmeasurable: 1, NotYet: 1, Unchecked: 1, Decided: 3}, Projects: 3, decidedIn: 3}
	if h.Kinds[1] != want {
		t.Errorf("sum %+v, want %+v", h.Kinds[1], want)
	}
	if in[0].Project != "/f" {
		t.Error("the input was reordered")
	}
}

// TestProjectsHistoryText pins the whole layout, and says a sentence only
// from 3 decided outcomes in 2 projects that have one.
func TestProjectsHistoryText(t *testing.T) {
	a := projectHistoryOf("/work/a", map[string][]string{
		"enough":      {OutcomeStuck, OutcomeRegressed},
		"one project": {OutcomeStuck, OutcomeHolding, OutcomeStuck},
		"too few":     {OutcomeStuck},
	})
	a.History.Fixes[1].Title = "tab\there\u202e"
	a.History.Fixes[2].Title = ""
	b := projectHistoryOf("/work/b", map[string][]string{
		"enough": {OutcomeHolding}, "one project": {OutcomeNotYet}, "too few": {OutcomeRemoved}})
	b.Found = false
	c := ProjectHistory{Project: "/work/c", Found: true, Error: "broken\nfile"}
	got := ProjectsHistoryText(BuildProjectsHistory([]ProjectHistory{a, b, c}))
	want := `/work/a
  id-enough       title                    regressed  applied 2 times
  id-one project  tab\011here\342\200\256  stuck      applied 3 times
  id-too few      -                        stuck      applied 1 time

/work/b  (directory not found)
  id-enough       title  holding  applied 1 time
  id-one project  title  not_yet  applied 1 time
  id-too few      title  removed  applied 1 time

/work/c
  error: broken\012file

KIND         FIXES  DECIDED  STUCK  HOLDING  REGRESSED  REMOVED  REVERTED  OTHER  PROJECTS
enough       2      3        1      1        1          0        0         0      2
one project  2      3        2      1        0          0        0         1      2
too few      2      2        1      0        0          1        0         0      2

enough: 2 of 3 decided held or stuck, in 2 projects

OTHER counts not_yet, unmeasurable, edited and unchecked.
For reading only: each project still learns only from its own fixes.
`
	if got != want {
		t.Errorf("text:\n%s\nwant:\n%s", got, want)
	}
	got = ProjectsHistoryText(BuildProjectsHistory([]ProjectHistory{c}))
	if want := "/work/c\n  error: broken\\012file\n\nFor reading only: each project still learns only from its own fixes.\n"; got != want {
		t.Errorf("nothing readable:\n%s", got)
	}
}
