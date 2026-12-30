package coach

import (
	"strings"
	"testing"
	"time"
)

func storyDay(month, day int) *time.Time {
	t := time.Date(2099, time.Month(month), day, 9, 0, 0, 0, time.UTC)
	return &t
}

// kinds is the story's events as "kind at" lines, dates only.
func kinds(s Story) string {
	var out []string
	for _, e := range s.Events {
		out = append(out, e.Kind+" "+e.Day())
	}
	return strings.Join(out, "\n")
}

// TestBuildStoryOrder: a proposed week stands before the apply that came from
// a later week, a check of the same moment as a rewording belongs to the new
// words, a check outside every episode is counted and not listed, and the
// order of the inputs changes nothing.
func TestBuildStoryOrder(t *testing.T) {
	recs := []Record{
		{Action: ActionApplied, ID: "a", Rule: RuleHarness, Target: "/h/CLAUDE.md", AppliedAt: storyDay(1, 12), Label: "2099-01-11", Title: "Read first"},
		{Action: ActionReworded, ID: "a", Rule: RuleHarness, Target: "/h/CLAUDE.md", RewordedAt: storyDay(1, 26), ByHand: true},
		{Action: ActionReverted, ID: "a", Rule: RuleHarness, Target: "/h/CLAUDE.md", RevertedAt: storyDay(2, 3)},
		{Action: ActionApplied, ID: "b", Rule: RuleShell, Target: "/h/CLAUDE.md", AppliedAt: storyDay(1, 12)},
	}
	check := func(id string, at *time.Time, outcome string) Verdict {
		return Verdict{CheckedAt: *at, ID: id, Outcome: outcome, Reason: "synthetic"}
	}
	vs := []Verdict{
		check("a", storyDay(1, 5), OutcomeNotYet), // before the apply
		check("a", storyDay(1, 19), OutcomeHolding),
		check("a", storyDay(1, 26), OutcomeNotYet), // the moment of the rewording
		check("a", storyDay(2, 3), OutcomeStuck),   // the moment of the revert
		check("b", storyDay(1, 19), OutcomeStuck),
	}
	proposed := map[string][]string{"a": {"2099-01-04", "2099-01-11", "2099-02-08"}}
	const want = `proposed 2099-01-04
applied 2099-01-12
checked 2099-01-19
reworded 2099-01-26
checked 2099-01-26
reverted 2099-02-03
proposed 2099-02-08`
	s, ok := BuildStory(recs, vs, proposed, "a")
	if !ok || kinds(s) != want {
		t.Errorf("story:\n%s", kinds(s))
	}
	if s.ChecksOutside != 2 || s.ID != "a" || s.Kind != "R3:claude_md" || s.state() != "reverted" {
		t.Errorf("head: %d outside, %q, %q, %q", s.ChecksOutside, s.ID, s.Kind, s.state())
	}
	if e := s.Events[4]; e.Verdict == nil || e.Verdict.Outcome != OutcomeNotYet {
		t.Errorf("the check at the rewording: %+v", e)
	}
	if e := s.Events[3]; !e.ByHand {
		t.Errorf("the rewording was by hand: %+v", e)
	}
	text := StoryText(s)
	for _, line := range []string{"a  R3  Read first  R3:claude_md  reverted\n", "applied 2099-01-12 (from 2099-01-11)\n",
		"reworded 2099-01-26 by hand\n", "checked 2099-01-19  holding  synthetic\n", "2 checks while it was not applied: not shown\n"} {
		if !strings.Contains(text, line) {
			t.Errorf("missing %q in:\n%s", line, text)
		}
	}

	var back []Record
	for i := len(recs) - 1; i >= 0; i-- {
		back = append(back, recs[i])
	}
	var vback []Verdict
	for i := len(vs) - 1; i >= 0; i-- {
		vback = append(vback, vs[i])
	}
	if r, _ := BuildStory(back, vback, proposed, "a"); StoryText(r) != text {
		t.Errorf("the order of the inputs changed the story:\n%s", StoryText(r))
	}
	if _, ok := BuildStory(recs, vs, proposed, "c"); ok {
		t.Error("an ID without a record has a story")
	}
}

// TestStoryStates is the head line's last word for each way a fix can stand.
func TestStoryStates(t *testing.T) {
	apply := Record{Action: ActionApplied, ID: "a", Rule: RuleHarness, Target: "/h/CLAUDE.md", AppliedAt: storyDay(1, 12)}
	for want, in := range map[string]struct {
		recs []Record
		vs   []Verdict
	}{
		"applied, not checked yet": {recs: []Record{apply}},
		"applied, holding":         {recs: []Record{apply}, vs: []Verdict{{CheckedAt: *storyDay(1, 19), ID: "a", Outcome: OutcomeHolding}}},
		// An apply an older version wrote without its time opens no episode.
		"never applied": {recs: []Record{{Action: ActionApplied, ID: "a", Rule: RuleHarness, Target: "/h/CLAUDE.md"}}},
	} {
		s, ok := BuildStory(in.recs, in.vs, nil, "a")
		if !ok || s.state() != want {
			t.Errorf("want %q, got %q (%v)", want, s.state(), ok)
		}
	}
	// A revert that kept no time is printed as one, and no date is made up.
	// Neither is a week for an apply that names none.
	s, _ := BuildStory([]Record{apply, {Action: ActionReverted, ID: "a"}}, nil, nil, "a")
	if text := StoryText(s); !strings.Contains(text, "reverted (no date recorded)\n") || !strings.Contains(text, "applied 2099-01-12\n") {
		t.Errorf("a revert without a time, an apply without a week:\n%s", text)
	}
}

// TestCheckedText is the cells of a check line: the count of the latest
// window only, a word and never a 0 where the window has no count, the saved
// week named once, and nothing added to a line that has no counts.
func TestCheckedText(t *testing.T) {
	before := &WeekCount{Window: "2099-01-11", Count: 5}
	two := []WeekCount{{Window: "2099-01-18", Count: 4}, {Window: "2099-01-25", Count: 0}}
	for want, v := range map[string]Verdict{
		"holding  5 to 0  why": {Outcome: OutcomeHolding, Before: before, After: two, Reason: "why"},
		"unmeasurable  5 to not saved  why": {Outcome: OutcomeUnmeasurable, Before: before, After: two, Reason: "why",
			Incomplete: []Incomplete{{Window: "2099-01-25", Of: "sessions", Read: 2, Expected: 4, Gap: GapNotSaved}}},
		"unmeasurable  5 to -  why": {Outcome: OutcomeUnmeasurable, Before: before, After: two, Reason: "why",
			Incomplete: []Incomplete{{Window: "2099-01-25", Of: "transcripts", Expected: 4}}},
		"holding  5 to 0 from the saved week  why": {Outcome: OutcomeHolding, Before: before, After: two, Reason: "why",
			Saved: []string{"2099-01-25"}},
		"holding  5 to 0  why, from the saved week": {Outcome: OutcomeHolding, Before: before, After: two,
			Reason: "why, from the saved week", Saved: []string{"2099-01-25"}},
		// The saved week was the one before, not the one shown.
		"holding  5 to 0  other": {Outcome: OutcomeHolding, Before: before, After: two, Reason: "other", Saved: []string{"2099-01-18"}},
		"not_yet  5 to -  why":   {Outcome: OutcomeNotYet, Before: before, Reason: "why"},
		"removed  why":           {Outcome: OutcomeRemoved, Reason: "why"},
		"stuck":                  {Outcome: OutcomeStuck},
	} {
		if got := checkedText(v); got != want {
			t.Errorf("want %q, got %q", want, got)
		}
	}
}

// TestLatestWindow: the latest window a check judged with what stands for it,
// a word where the window was not counted whole, and false for a check that
// judged none.
func TestLatestWindow(t *testing.T) {
	v := Verdict{Rule: RuleHarness, After: []WeekCount{{Window: "2099-01-18", Count: 3}, {Window: "2099-01-25", Count: 4}}}
	if label, value, ok := v.LatestWindow(); label != "2099-01-25" || value != "4" || !ok {
		t.Errorf("counted: %q %q %v", label, value, ok)
	}
	v.Incomplete = []Incomplete{{Window: "2099-01-25", Read: 2, Expected: 4, Gap: GapNotSaved}}
	if label, value, ok := v.LatestWindow(); label != "2099-01-25" || value != GapNotSaved || !ok {
		t.Errorf("not counted whole: %q %q %v", label, value, ok)
	}
	if label, value, ok := (Verdict{}).LatestWindow(); label != "" || value != "-" || ok {
		t.Errorf("no window: %q %q %v", label, value, ok)
	}
}
