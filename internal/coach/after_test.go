package coach

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
)

var (
	afterApplied = time.Date(2026, 1, 11, 9, 0, 0, 0, time.UTC)
	afterChecked = time.Date(2026, 1, 25, 8, 0, 0, 0, time.UTC)
)

// TestAfterTextPrintsNoFieldRaw is TestShowTextPrintsNoFieldRaw for AfterText.
func TestAfterTextPrintsNoFieldRaw(t *testing.T) {
	var fields []string
	esc := func(name string) string {
		fields = append(fields, name)
		return fmt.Sprintf("\x1b[%dm", len(fields))
	}
	out := AfterText(After{
		Record: Record{ID: esc("ID"), Rule: esc("rule"), Title: esc("title"), Target: esc("target"), Change: "- " + esc("change"), AppliedAt: &afterApplied},
		Gone:   esc("gone"), Verdict: &Verdict{Outcome: esc("outcome"), Reason: esc("reason")},
		Groups: []AfterGroup{{Sessions: 2, Read: 1, Moments: []failures.Moment{{Subject: esc("subject")}}, Lost: []string{esc("lost")}}},
	})
	out += AfterText(After{Record: Record{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFriction, Key: esc("label")}, AppliedAt: &afterApplied},
		Groups: []AfterGroup{{Sessions: 1, Facets: 1, Repeats: []ShownSession{{ID: esc("session"), Facets: true}}}}})
	for i, name := range fields {
		if strings.Contains(out, fmt.Sprintf("\x1b[%dm", i+1)) || !strings.Contains(out, fmt.Sprintf("\\033[%dm", i+1)) {
			t.Errorf("%s is printed raw or not at all", name)
		}
	}
}

// TestAfterTextGroup pins the lines under a group's heading.
func TestAfterTextGroup(t *testing.T) {
	r2 := Record{Rule: RuleFriction, Change: frictionRates[0].change}
	r1 := Record{Rule: RuleCorrection}
	r5 := Record{Rule: RuleShell}
	counted := func(w WeekCount) *Verdict { return &Verdict{CheckedAt: afterChecked, After: []WeekCount{w}} }
	for name, c := range map[string]struct {
		rec     Record
		verdict *Verdict
		g       AfterGroup
		want    string
	}{
		"no moments in what could be read": {r5, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Read: 2}, "not judged yet\n   transcripts read for 2 of 3 sessions\n   0 moments (2 of 3 sessions read)\n"},
		"nothing to read, facets left":     {r5, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Facets: 3}, "not judged yet\n   cannot be shown: none of its 3 sessions could be read\n"},
		"no facets yet, R1":                {r1, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Read: 3}, "not judged yet\n   cannot be shown: none of its 3 sessions has facets, which weekly-insights extract makes\n"},
		"no facets yet, R2":                {r2, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Read: 3}, "not judged yet\n   cannot be shown: none of its 3 sessions has facets, which weekly-insights extract makes\n"},
		"R2 needs no transcript":           {r2, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Facets: 2}, "not judged yet\n   facets found for 2 of 3 sessions\n   0 sessions, their facets count unverified_claim 0 times: 0 a session with facets (2 of 3 sessions have facets)\n"},
		"R1 with both partly gone": {r1, nil, AfterGroup{Kind: GroupOpen, Sessions: 4, Read: 3, Facets: 2},
			"not judged yet\n   transcripts read for 3 of 4 sessions\n   facets found for 2 of 4 sessions\n   the correction is shown in 0 sessions (3 of 4 sessions read, 2 of 4 sessions have facets)\n"},
		"R1 needs a transcript": {r1, nil, AfterGroup{Kind: GroupOpen, Sessions: 3, Facets: 3}, "not judged yet\n   cannot be shown: none of its 3 sessions could be read\n"},
		"another count": {r5, nil, AfterGroup{Sessions: 1, Read: 1, Count: &WeekCount{Count: 2}},
			"judged by coach check\n   transcripts read for 1 of 1 session\n   0 moments; coach check counts 2\n   these do not agree: a file is gone or changed since the count, or a quote is not in the turns read\n"},
		"another rate": {r2, nil, AfterGroup{Sessions: 1, Facets: 1, Rate: 0.5, Count: &WeekCount{Rate: 0.25}},
			"judged by coach check\n   facets found for 1 of 1 session\n   0 sessions, their facets count unverified_claim 0 times: 0.5 a session with facets; coach check counts 0.25\n   these do not agree: a file is gone or changed since the count, or a quote is not in the turns read\n"},
		"begun before the apply": {r5, nil, AfterGroup{Kind: GroupRanOn, Sessions: 5, Read: 5},
			"not judged: sessions that began before the fix, after it was applied\n   0 moments\n"},
		"the verdict counted another window": {r5, counted(WeekCount{Window: "a", Count: 9}), AfterGroup{Sessions: 1, Read: 1, Count: &WeekCount{Window: "b"}},
			"judged by coach check\n   transcripts read for 1 of 1 session\n   0 moments; coach check counts 0\n"},
	} {
		c.rec.AppliedAt = &afterApplied
		c.g.Start, c.g.End = afterApplied, afterChecked
		out := AfterText(After{Record: c.rec, Verdict: c.verdict, Groups: []AfterGroup{c.g}})
		if !strings.HasSuffix(out, "\n== 2026-01-11 09:00 UTC .. 2026-01-25 08:00 UTC, "+c.want) {
			t.Errorf("%s:\n%s\nwant the end\n%s", name, out, c.want)
		}
	}
}
