package coach

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

var (
	frictionGap = Metric{Kind: MetricFriction, Key: "wrong_approach"}
	hookGap     = Metric{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}
)

// draftedRec is an applied M1 record for metric m whose baseline window
// 2026-11-29 measured before.
func draftedRec(m *Metric, change string, before WeekCount) Record {
	r := checkRec(RuleDrafted, change, before)
	r.Source, r.Metric = SourceModel, m
	return r
}

// mdDrafted is CLAUDE.md holding change under its model-drafted marker.
func mdDrafted(id, change string) string {
	return "# Mine\n\n" + ManagedHeading + "\n\n<!-- weekly-insights:" + id + " 2026-11-30 model-drafted -->\n" + change + "\n"
}

// frictionWeek is the baseline window and one later window with n
// substantive sessions, withFacets of them with facets, and events of the
// drafted label.
func frictionWeek(src string, n, withFacets, events int) []snapshot.Snapshot {
	base := checkSnap("2026-11-29", 12, "canonical")
	after := checkSnap("2026-12-08", n, src)
	after.Sessions.WithFacets = withFacets
	after.Friction = map[string]int{"wrong_approach": events, "other": 9}
	return []snapshot.Snapshot{base, after}
}

func TestCheckDraftedOutcomes(t *testing.T) {
	fr := "- Before a change that touches more than one file, state the approach and wait for a yes."
	hk := "- When the guard hook blocks a command, read its message and change the command instead of retrying it."
	frRec := func() Record { return draftedRec(&frictionGap, fr, WeekCount{Count: 4, Rate: 0.4}) }
	hkRec := func() Record { return draftedRec(&hookGap, hk, WeekCount{Count: 5}) }
	frMD, hkMD := Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", fr)}, Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", hk)}
	hook := failures.Failure{Class: failures.ClassHookBlocked, Detail: "/home/u/.claude/hooks/guard.sh/"}
	otherHook := failures.Failure{Class: failures.ClassHookBlocked, Detail: "/home/u/.claude/hooks/lint.sh"}
	mixed := func(n int) func(snapshot.Snapshot) Calls {
		return func(s snapshot.Snapshot) Calls {
			c := failing(n, hook)(s)
			c.Failures = append(c.Failures, otherHook, otherHook, otherHook, otherHook)
			return c
		}
	}
	hkWeek := func(src string) []snapshot.Snapshot {
		return []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, src)}
	}
	noMetric := draftedRec(nil, fr, WeekCount{Count: 4, Rate: 0.4})
	unknownKind := draftedRec(&Metric{Kind: "mystery", Key: "x"}, fr, WeekCount{Count: 4, Rate: 0.4})

	cases := []checkCase{
		// friction: rate per session with facets, rounded to 2 places,
		// shift counted in events at the latest window's substantive
		// sessions.
		{"friction stuck", frRec(), frictionWeek("canonical", 10, 10, 1), nil, frMD, OutcomeStuck, "0.4/session to 0.1/session"},
		{"friction two events is noise", frRec(), frictionWeek("canonical", 10, 10, 2), nil, frMD, OutcomeHolding, "0.4/session to 0.2/session, within the noise floor"},
		{"friction rounds to 2 places", frRec(), frictionWeek("canonical", 12, 12, 1), nil, frMD, OutcomeStuck, "0.4/session to 0.08/session"},
		{"friction regressed", frRec(), frictionWeek("canonical", 10, 10, 8), nil, frMD, OutcomeRegressed, "0.4/session to 0.8/session"},
		{"friction not yet", frRec(), frictionWeek("canonical", 10, 10, 1)[:1], nil, frMD, OutcomeNotYet, "no complete 7d window"},
		{"friction facet source changed", frRec(), frictionWeek("builtin", 10, 10, 1), nil, frMD, OutcomeUnmeasurable, "facet source changed"},
		{"friction block gone, marker kept", frRec(), frictionWeek("canonical", 10, 10, 1), nil,
			Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", "\n- something else")}, OutcomeRemoved, "keeps the comment but its block is gone"},
		{"friction all gone", frRec(), frictionWeek("canonical", 10, 10, 1), nil, Files{ClaudeMD: "# Mine\n"}, OutcomeRemoved, "no longer has its comment or its block"},
		{"no metric", noMetric, frictionWeek("canonical", 10, 10, 1), nil, frMD, OutcomeUnmeasurable, "the drafted fix carries no metric"},
		{"unknown metric kind", unknownKind, frictionWeek("canonical", 10, 10, 1), nil, frMD, OutcomeUnmeasurable, "the drafted fix carries no metric"},
		// failure: the class and key the gap grouped by; other hooks never
		// count.
		{"failure stuck", hkRec(), hkWeek("canonical"), mixed(1), hkMD, OutcomeStuck, "5 to 1"},
		{"failure two events is noise", hkRec(), hkWeek("canonical"), mixed(3), hkMD, OutcomeHolding, "5 to 3, within the noise floor"},
		{"failure three events is not noise", hkRec(), hkWeek("canonical"), mixed(2), hkMD, OutcomeStuck, "5 to 2"},
		{"failure regressed", hkRec(), hkWeek("canonical"), mixed(9), hkMD, OutcomeRegressed, "5 to 9"},
		{"failure not yet", hkRec(), hkWeek("canonical")[:1], mixed(1), hkMD, OutcomeNotYet, "no complete 7d window"},
		{"failure facet source changed", hkRec(), hkWeek("builtin"), mixed(1), hkMD, OutcomeUnmeasurable, "facet source changed"},
		{"failure block gone, marker kept", hkRec(), hkWeek("canonical"), mixed(1),
			Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", "\n- something else")}, OutcomeRemoved, "keeps the comment but its block is gone"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Check(c.rec, c.snaps, c.calls, c.files)
			if v.Outcome != c.want || !strings.Contains(v.Reason, c.inWhy) {
				t.Fatalf("got %s (%s), want %s containing %q", v.Outcome, v.Reason, c.want, c.inWhy)
			}
		})
	}
}

// MCP and residue failures count by the same key the gap grouped them by.
func TestCheckDraftedFailureKeys(t *testing.T) {
	snaps := []snapshot.Snapshot{checkSnap("2026-11-29", 12, "canonical"), checkSnap("2026-12-08", 12, "canonical")}
	calls := func(snapshot.Snapshot) Calls {
		return Calls{Read: 12, Sessions: 12, Failures: []failures.Failure{
			{Class: failures.ClassMCPError, Detail: "tracker"}, {Class: failures.ClassMCPError, Detail: "wiki"},
			{Class: failures.ClassOther, Signature: "exit status N"}, {Class: failures.ClassOther, Signature: "exit status N"},
			{Class: failures.ClassHookBlocked, Detail: ""},
		}}
	}
	for m, want := range map[Metric]int{
		{Kind: MetricFailure, Class: failures.ClassMCPError, Key: "tracker"}:     1,
		{Kind: MetricFailure, Class: failures.ClassOther, Key: "exit status N"}:  2,
		{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}: 0,
	} {
		m := m
		rec := draftedRec(&m, "- x", WeekCount{Count: 9})
		v := Check(rec, snaps, calls, Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", "- x")})
		if len(v.After) != 1 || v.After[0].Count != want || v.Metric == nil || *v.Metric != m {
			t.Errorf("%s: after %+v metric %+v, want count %d", m.GapKey(), v.After, v.Metric, want)
		}
	}
}

// The verdict of a friction draft prints rates, of a failure draft counts,
// and the coach page badges drafted rows.
func TestDraftedVerdictRendering(t *testing.T) {
	fr := "- State the approach first."
	v := Check(draftedRec(&frictionGap, fr, WeekCount{Count: 4, Rate: 0.4}), frictionWeek("canonical", 10, 10, 1), nil,
		Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", fr)})
	hv := Check(draftedRec(&hookGap, fr, WeekCount{Count: 5}), frictionWeek("canonical", 10, 10, 1),
		failing(1, failures.Failure{Class: failures.ClassHookBlocked, Detail: "guard.sh"}), Files{ClaudeMD: mdDrafted("aaaaaaaaaaaa", fr)})
	text := CheckText([]Verdict{v, hv})
	t.Logf("coach check:\n%s", text)
	lines := strings.Split(text, "\n")
	if !strings.Contains(lines[1], "M1 ") || !strings.Contains(lines[1], "0.4  ") || !strings.Contains(lines[1], "0.1  ") ||
		!strings.Contains(lines[2], " 5 ") || !strings.Contains(lines[2], " 1 ") || len(strings.Fields(lines[0])) != 9 {
		t.Errorf("table:\n%s", text)
	}
	page := HTMLWith(Result{}, []Verdict{v, {ID: "bbbbbbbbbbbb", Rule: RuleHarness, Outcome: OutcomeStuck}}, "Coach")
	if strings.Count(page, `<span class="badge">model-drafted</span>`) != 1 || !strings.Contains(page, `<td class="verdict">stuck</td>`) {
		t.Errorf("page:\n%s", page)
	}
	b, _ := json.Marshal(v)
	if !strings.Contains(string(b), `"metric":{"kind":"friction","key":"wrong_approach"}`) {
		t.Errorf("verdict json %s", b)
	}
	if b, _ := json.Marshal(Verdict{Rule: RuleHarness}); strings.Contains(string(b), "metric") {
		t.Errorf("a rule's verdict carries a metric: %s", b)
	}
}

func TestTrendMetricForDrafted(t *testing.T) {
	for _, c := range []struct {
		m    *Metric
		want string
	}{{&frictionGap, snapshot.RateFrictionPerSession}, {&hookGap, "failures_per_session"}, {nil, ""}, {&Metric{Kind: "mystery"}, ""}} {
		if got := TrendMetric(Record{Rule: RuleDrafted, Metric: c.m}); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.m, got, c.want)
		}
	}
}

// A friction gap's evidence carries the rate the check compares against.
func TestDraftedEvidenceCarriesRate(t *testing.T) {
	gs, _ := Gaps(gapSnap(map[string]int{"wrong_approach": 4}), nil, Result{})
	p := draftProposal(gs[0], "t", "- x")
	if len(p.Evidence.Weeks) != 1 || p.Evidence.Weeks[0].Rate != 0.4 || p.Evidence.Weeks[0].Count != 4 {
		t.Fatalf("evidence %+v", p.Evidence)
	}
}

// draftHistory is apply records and verdicts for drafted fixes of the gap
// friction:wrong_approach (and one of another gap), each ending as named.
func draftHistory(outcomes map[string]string, gap Metric) ([]Record, []Verdict) {
	var recs []Record
	var vs []Verdict
	i := 0
	for _, id := range sortedKeys(outcomes) {
		at := time.Date(2026, 10, 1+i, 9, 0, 0, 0, time.UTC)
		i++
		g := gap
		recs = append(recs, Record{Action: ActionApplied, ID: id, Rule: RuleDrafted, Target: "/c/CLAUDE.md", AppliedAt: &at,
			Label: "2026-10-01", Days: 7, Title: "draft " + id, Change: "- Drafted text " + id + ".", Source: SourceModel, Metric: &g})
		switch o := outcomes[id]; o {
		case OutcomeReverted:
			back := at.Add(time.Hour)
			recs = append(recs, Record{Action: ActionReverted, ID: id, Rule: RuleDrafted, Target: "/c/CLAUDE.md", RevertedAt: &back})
		default:
			vs = append(vs, Verdict{ID: id, Rule: RuleDrafted, Outcome: o, CheckedAt: at.AddDate(0, 0, 8)})
		}
	}
	return recs, vs
}

func TestHistoryDraftedAggregate(t *testing.T) {
	recs, vs := draftHistory(map[string]string{"d1": OutcomeStuck, "d2": OutcomeReverted}, frictionGap)
	more, mvs := draftHistory(map[string]string{"h1": OutcomeRemoved, "h2": OutcomeNotYet}, hookGap)
	rule := applyRec("r1", RuleHarness, "/c/CLAUDE.md", "2026-10-01", "2026-10-02")
	h := BuildHistory(append(append(recs, more...), rule), append(append(vs, mvs...), verdictAt("r1", OutcomeStuck, "2026-10-10")), nil)
	k, ok := h.ByKind("M1:friction:wrong_approach")
	if !ok || k.Fixes != 2 || k.Stuck != 1 || k.Reverted != 1 {
		t.Fatalf("two drafts for one gap did not land in one kind: %+v", h.Kinds)
	}
	d := h.Drafted
	if d.Kind != RuleDrafted || d.Fixes != 4 || d.Stuck != 1 || d.Reverted != 1 || d.Removed != 1 || d.NotYet != 1 || d.Decided != 3 {
		t.Fatalf("drafted aggregate %+v", d)
	}
	if got := h.DraftedLine(); got != "model drafts overall: 1 stuck, 2 rejected of 3 decided" {
		t.Errorf("line %q", got)
	}
	text := HistoryText(h)
	t.Logf("coach history:\n%s", text)
	if !strings.Contains(text, "\nmodel drafts overall: 1 stuck, 2 rejected of 3 decided (4 fixes)\n") {
		t.Errorf("history text:\n%s", text)
	}
	if text := HistoryText(BuildHistory([]Record{rule}, nil, nil)); strings.Contains(text, "model drafts") {
		t.Errorf("drafted line without drafted fixes:\n%s", text)
	}
	b, _ := json.Marshal(h)
	if !strings.Contains(string(b), `"drafted":{"kind":"M1","fixes":4`) {
		t.Errorf("json %s", b)
	}
	// The learned line of a drafted proposal carries the overall record; a
	// rule's does not.
	l, _ := learn(&h, "new", "M1:friction:wrong_approach", 4)
	if !strings.Contains(l.Line(), "model drafts overall: 1 stuck, 2 rejected of 3 decided") {
		t.Errorf("drafted learned %q", l.Line())
	}
	if l, _ := learn(&h, "r1", "R3:claude_md", 4); strings.Contains(l.Line(), "model drafts") {
		t.Errorf("rule learned %q", l.Line())
	}
}

func TestWithDraftHistory(t *testing.T) {
	gs := draftFixture(t)
	recs, vs := draftHistory(map[string]string{
		"a1": OutcomeReverted, "a2": OutcomeRemoved, "a3": OutcomeRegressed, "a4": OutcomeReverted,
		"a5": OutcomeStuck, "a6": OutcomeStuck, "a7": OutcomeHolding, "a8": OutcomeNotYet,
	}, frictionGap)
	// A drafted fix whose change is long and holds a path is redacted and
	// truncated like a friction example.
	long := "- Never edit /work/secret-project/pkg/db.go " + strings.Repeat("again and ", 60)
	recs[0].Change = long
	h := BuildHistory(recs, vs, nil)
	out, notes := WithDraftHistory(gs, recs, h)
	if len(out) != 2 || len(notes) != 0 {
		t.Fatalf("gaps %v notes %v", keys(out), notes)
	}
	fr := out[0]
	// Newest first: a4, a3, a2 rejected (a1 is over the cap), a6 stuck.
	want := []string{"- Drafted text a4.", "- Drafted text a3.", "- Drafted text a2."}
	if strings.Join(fr.Rejected, "|") != strings.Join(want, "|") || fr.Worked != "- Drafted text a6." {
		t.Fatalf("rejected %q worked %q", fr.Rejected, fr.Worked)
	}
	if len(out[1].Rejected) != 0 || out[1].Worked != "" {
		t.Errorf("history leaked to another gap: %+v", out[1])
	}
	input, kept, _ := DraftInput(out)
	t.Logf("draft stdin:\n%s", input)
	if len(kept) != 2 || strings.Count(input, RejectedDraftLabel+": ") != 3 || strings.Count(input, WorkedDraftLabel+": ") != 1 ||
		!strings.Contains(input, "Example: Chose the wrong approach in <path> after reading <url>\n"+
			RejectedDraftLabel+": - Drafted text a4.\n") ||
		!strings.Contains(input, WorkedDraftLabel+": - Drafted text a6.\n\nGap: failure:mcp_error:tracker\n") {
		t.Errorf("stdin:\n%s", input)
	}
	for _, never := range []string{"a7", "a8", "a5", "a1"} {
		if strings.Contains(input, "text "+never+".") {
			t.Errorf("stdin carries %s", never)
		}
	}
	// The cap moves: with a1 newest, the long line is sent, redacted and
	// truncated.
	recs[0].AppliedAt = ptr(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	recs[1].RevertedAt = ptr(time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC))
	out, _ = WithDraftHistory(gs, recs, BuildHistory(recs, vs, nil))
	got := out[0].Rejected[0]
	if strings.Contains(got, "/work") || !strings.Contains(got, "<path>") || len([]rune(got)) != maxDetailRunes {
		t.Errorf("long rejected draft sent as %q (%d runes)", got, len([]rune(got)))
	}
}

func ptr(t time.Time) *time.Time { return &t }

// A gap whose kind the kind rule suppresses is not drafted, with a note.
func TestWithDraftHistorySuppressedKind(t *testing.T) {
	gs := draftFixture(t)
	recs, vs := draftHistory(map[string]string{"b1": OutcomeReverted, "b2": OutcomeRemoved, "b3": OutcomeRegressed, "b4": OutcomeReverted}, frictionGap)
	out, notes := WithDraftHistory(gs, recs, BuildHistory(recs, vs, nil))
	if len(out) != 1 || out[0].Key != "failure:mcp_error:tracker" {
		t.Fatalf("suppressed gap still drafted: %v", keys(out))
	}
	want := "drafts for friction:wrong_approach were rejected 4 of 4 times; not drafting it again; `coach history` shows them"
	if len(notes) != 1 || notes[0] != want {
		t.Fatalf("notes %q", notes)
	}
	// Three decided fixes are one short of the kind rule.
	recs, vs = draftHistory(map[string]string{"b1": OutcomeReverted, "b2": OutcomeRemoved, "b3": OutcomeRegressed}, frictionGap)
	if out, notes := WithDraftHistory(gs, recs, BuildHistory(recs, vs, nil)); len(out) != 2 || len(notes) != 0 {
		t.Fatalf("suppressed below the kind rule: %v %v", keys(out), notes)
	}
}

func TestDraftsNotStuck(t *testing.T) {
	recs, vs := draftHistory(map[string]string{"c1": OutcomeReverted, "c2": OutcomeRemoved, "c3": OutcomeHolding, "c4": OutcomeRegressed}, hookGap)
	line, ok := DraftsNotStuck(BuildHistory(recs, vs, nil))
	if !ok || line != "model-drafted fixes have not stuck yet (0 of 4); drafting anyway because --draft was given" {
		t.Fatalf("got %q %t", line, ok)
	}
	if _, ok := DraftsNotStuck(BuildHistory(recs[:len(recs)-1], vs, nil)); ok {
		t.Error("three decided drafts are not enough for the line")
	}
	recs, vs = draftHistory(map[string]string{"c1": OutcomeReverted, "c2": OutcomeRemoved, "c3": OutcomeStuck, "c4": OutcomeRegressed}, hookGap)
	if _, ok := DraftsNotStuck(BuildHistory(recs, vs, nil)); ok {
		t.Error("the line printed although a draft stuck")
	}
}
