package coach

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// An M1 proposal goes through the same apply, record, check and revert path
// as a rule's, with the model-drafted marker.
func TestDraftedApplyRecordCheckRevert(t *testing.T) {
	opt, claude, reports := dirs(t)
	md := filepath.Join(claude, "CLAUDE.md")
	put(t, md, "# Mine\n", 0o600)
	p := drafted("- Before a large change, state the approach and wait for a yes.")
	out, err := Apply([]Proposal{p}, opt)
	if err != nil || !strings.Contains(out[0].Diff, "+<!-- weekly-insights:"+p.ID+" 2026-11-30 model-drafted -->") {
		t.Fatalf("dry run %v %+v", err, out)
	}
	opt.Write = true
	if _, err := Apply([]Proposal{p}, opt); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(get(t, md), "<!-- weekly-insights:"+p.ID+" 2026-11-30 model-drafted -->\n"+p.Change+"\n") {
		t.Fatalf("CLAUDE.md:\n%s", get(t, md))
	}
	recs, _ := Records(reports)
	if len(recs) != 1 || recs[0].Source != SourceModel || recs[0].Metric == nil || *recs[0].Metric != *p.Metric ||
		recs[0].Rule != RuleDrafted || recs[0].Backup == "" {
		t.Fatalf("record %+v", recs)
	}
	if ok, why := stillPresent(recs[0], Files{ClaudeMD: get(t, md)}); !ok {
		t.Fatalf("check does not see the drafted fix: %s", why)
	}
	v := Check(recs[0], nil, nil, Files{ClaudeMD: get(t, md)})
	if !v.Present || v.Outcome != OutcomeNotYet {
		t.Fatalf("verdict %+v", v)
	}
	// Applying it again is a no-op: the marker is found.
	if out, err := Apply([]Proposal{p}, opt); err != nil || !strings.Contains(out[0].Note, "already applied") {
		t.Fatalf("reapply %v %+v", err, out)
	}
	if _, err := Revert(p.ID, opt); err != nil || get(t, md) != "# Mine\n" {
		t.Fatalf("revert %v, left %q", err, get(t, md))
	}
}

// Drafted proposals rank with the rules' output, are deduplicated against
// CLAUDE.md, and learn at their gap.
func TestProposeWithDrafted(t *testing.T) {
	in := fixture()
	p := drafted("- Before a large change, state the approach and wait for a yes.")
	p.ID = "stale-id-set-by-anyone"
	bad := drafted("- See https://example.com")
	in.Drafted = []Proposal{p, bad}
	r := Propose(in)
	var got *Proposal
	for i := range r.Proposals {
		if r.Proposals[i].Rule == RuleDrafted {
			got = &r.Proposals[i]
		}
	}
	if got == nil || got.ID != proposalID(RuleDrafted, TargetClaudeMD, p.Change) || got.Score != 4 ||
		got.Status != StatusNew || got.Source != SourceModel {
		t.Fatalf("drafted proposal %+v in %v", got, rulesOf(r))
	}
	if !strings.Contains(strings.Join(r.Notes, "|"), "M1 proposal") {
		t.Errorf("invalid draft not noted: %v", r.Notes)
	}
	in.Drafted = []Proposal{p}
	in.ClaudeMD = "- before a LARGE change, state the approach and wait for a yes"
	for _, q := range Propose(in).Proposals {
		if q.Rule == RuleDrafted && q.Status != StatusAlreadyPresent {
			t.Errorf("CLAUDE.md duplicate not detected: %+v", q)
		}
	}
	// History of an earlier, differently worded draft for the same gap moves
	// this one: the kind is the gap.
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	recs := []Record{}
	var vs []Verdict
	for i, id := range []string{"111111111111", "222222222222"} {
		a := at.AddDate(0, 0, 7*i)
		recs = append(recs, Record{Action: ActionApplied, ID: id, Rule: RuleDrafted, Target: "/c/CLAUDE.md", AppliedAt: &a,
			Label: "2026-11-01", Days: 7, Metric: p.Metric, Source: SourceModel})
		vs = append(vs, Verdict{ID: id, Outcome: OutcomeStuck, CheckedAt: a.AddDate(0, 0, 14)})
	}
	h := BuildHistory(recs, vs, nil)
	if k, ok := h.ByKind("M1:friction:wrong_approach"); !ok || k.Stuck != 2 {
		t.Fatalf("history kinds %+v", h.Kinds)
	}
	in.ClaudeMD = ""
	in.History = &h
	for _, q := range Propose(in).Proposals {
		if q.Rule == RuleDrafted && (q.Learning == nil || q.Learning.State != StateBoosted || q.Learning.Kind != "M1:friction:wrong_approach") {
			t.Errorf("drafted learning %+v", q.Learning)
		}
	}
	if KindOf(RuleDrafted, TargetClaudeMD, nil) != "M1:claude_md" || KindOf(RuleHarness, TargetClaudeMD, p.Metric) != "R3:claude_md" {
		t.Error("KindOf falls back to Kind")
	}
	if (Metric{Kind: MetricFailure, Class: "mcp_error", Key: "x"}).GapKey() != "failure:mcp_error:x" {
		t.Error("failure gap key")
	}
}

func TestDraftedLabelledInTextHTMLAndJSON(t *testing.T) {
	p := drafted("- Before a large change, state the approach and wait for a yes.")
	r := Result{Proposals: []Proposal{p, mdProposal("- Run the tests.")}, Suppressed: []Proposal{p}}
	text := TextAll(r, "coach", true)
	if strings.Count(text, "M1 [model-drafted] Confirm the approach") != 2 || strings.Contains(text, "R1 [model-drafted]") {
		t.Errorf("text:\n%s", text)
	}
	page := HTML(r, "Coach")
	if strings.Count(page, `<span class="badge">model-drafted</span>`) != 1 || !strings.Contains(page, DraftedLine) {
		t.Errorf("page:\n%s", page)
	}
	b, _ := json.Marshal(r)
	if !strings.Contains(string(b), `"source":"model"`) || !strings.Contains(string(b), `"metric":{"kind":"friction","key":"wrong_approach"}`) ||
		strings.Count(string(b), `"source"`) != 2 {
		t.Errorf("json %s", b)
	}
}

// Gaps drop out once a drafted proposal for them is in the result, so a
// second draft round asks for nothing already drafted.
func TestGapsSkipDraftedResult(t *testing.T) {
	cur := gapSnap(map[string]int{"wrong_approach": 4})
	gs, _ := Gaps(cur, nil, Result{})
	if len(gs) != 1 {
		t.Fatal(keys(gs))
	}
	r := Propose(Input{Current: cur, Drafted: []Proposal{drafted("- Before a large change, state the approach.")}})
	if gs, _ := Gaps(cur, nil, r); len(gs) != 0 {
		t.Fatalf("drafted gap gapped again: %v", keys(gs))
	}
}
