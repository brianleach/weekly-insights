package coach

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"unicode"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
	"github.com/brianleach/weekly-insights/internal/window"
)

func TestMomentMatch(t *testing.T) {
	denied := failures.Failure{Class: failures.ClassClassifierDenied, Tool: "Bash", Command: "cd /w && git status -s"}
	hook := failures.Failure{Class: failures.ClassHookBlocked, Detail: "hooks/guard.sh"}
	for name, c := range map[string]struct {
		p       Proposal
		yes, no failures.Failure
	}{
		"allow rule":           {Proposal{Rule: RuleDenied, Change: "Bash(git status:*)"}, denied, hook},
		"drafted for failures": {Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}}, hook, denied},
		"denied note":          {Proposal{Rule: RuleDenied, Change: "- Run `git status` as one plain command."}, denied, hook},
	} {
		match, err := MomentMatch(c.p)
		if err != nil || !match(c.yes) || match(c.no) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		p    Proposal
		want string
	}{
		"correction":           {Proposal{Rule: RuleCorrection}, "unknown rule"},
		"drafted for friction": {Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFriction, Key: "x"}}, "carries no metric"},
		"unknown text":         {Proposal{Rule: RuleShell, Change: "- Be good."}, "no known signature"},
	} {
		if _, err := MomentMatch(c.p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFrictionLabel(t *testing.T) {
	for name, c := range map[string]struct {
		p    Proposal
		want string
	}{
		"R2":                   {Proposal{Rule: RuleFriction, Change: frictionRates[1].change}, taxonomy.FrictionUnsanctionedAction},
		"drafted for friction": {Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFriction, Key: "wrong_approach"}}, "wrong_approach"},
		"drafted for failures": {Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFailure, Key: "guard.sh"}}, ""},
		"R3":                   {Proposal{Rule: RuleHarness}, ""},
	} {
		if got, err := FrictionLabel(c.p); err != nil || got != c.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
	if _, err := FrictionLabel(Proposal{Rule: RuleFriction, Change: "- Be good."}); err == nil {
		t.Error("an unknown R2 change is accepted")
	}
}

// TestFrictionRatesNameTheirLabel counts each label alone: the rate R2 reads
// must be the one that moves.
func TestFrictionRatesNameTheirLabel(t *testing.T) {
	for _, fr := range frictionRates {
		s := snapshot.Build(window.Result{Substantive: []model.Session{{Facets: &model.Facets{FrictionCounts: map[string]int{fr.label: 1}}}}}, 7, nil)
		if s.Rates[fr.key] != 1 {
			t.Errorf("%s does not count %s", fr.key, fr.label)
		}
	}
}

// TestSessionIDsMoveNothing proposes with and without the sessions behind each
// label: only the evidence's IDs may differ, and never in the page.
func TestSessionIDsMoveNothing(t *testing.T) {
	in := fixture()
	hook := failures.Failure{Session: "h1", Class: failures.ClassHookBlocked, Detail: "hooks/guard.sh"}
	other := failures.Failure{Session: "h2", Class: failures.ClassHookBlocked, Detail: "hooks/lint.sh"}
	in.Failures = append(in.Failures, hook, hook, other)
	friction, failure := drafted("- State the approach."), drafted("- Read what guard.sh says.")
	friction.Metric = &Metric{Kind: MetricFriction, Key: "wrong_approach"}
	failure.Metric = &Metric{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}
	in.Drafted = []Proposal{friction, failure}
	without := Propose(in)
	in.FrictionSessions = map[string][]string{taxonomy.FrictionUnverifiedClaim: {"u1", "u2"}, "wrong_approach": {"w1"}, "other": {"x"}}
	with := Propose(in)
	if a, b := HTML(without, "t"), HTML(with, "t"); a != b {
		t.Errorf("the page changed:\n%s\n%s", a, b)
	}
	got := map[string]string{}
	for i, p := range with.Proposals {
		q := without.Proposals[i]
		if p.Rule == RuleFriction || p.Rule == RuleDrafted {
			got[p.Change] = strings.Join(p.Evidence.SessionIDs, " ")
			p.Evidence.SessionIDs, q.Evidence.SessionIDs = nil, nil
		}
		if !reflect.DeepEqual(p, q) {
			t.Errorf("rank %d changed:\n%+v\n%+v", i+1, q, p)
		}
	}
	if want := map[string]string{frictionRates[0].change: "u1 u2", friction.Change: "w1", failure.Change: "h1"}; !reflect.DeepEqual(got, want) {
		t.Errorf("sessions %v, want %v", got, want)
	}
}

func TestOpenQuotes(t *testing.T) {
	long := strings.Repeat("word ", 31) + "endings are long"
	saved, cut := snapshot.SavedQuote(long)
	turns := []failures.Turn{{Words: "I know the Makefile."}, {Words: "Use MAKE -- not `go build`!\nPlease."}, {Words: "So: " + long}}
	for name, c := range map[string]struct {
		q     Quote
		found string
	}{
		"case and punctuation":            {Quote{Text: "use make, not go build."}, "Use MAKE"},
		"cut mid-word":                    {Quote{Text: saved, Cut: cut}, "So:"},
		"the same end without being cut":  {Quote{Text: saved}, ""},
		"part of a word at the start":     {Quote{Text: "ake not go build"}, ""},
		"part of a word at the end":       {Quote{Text: "i kno"}, ""},
		"not in the transcript":           {Quote{Text: "use make, never go build"}, ""},
		"a quote without a word is lost":  {Quote{Text: "?!", Cut: true}, ""},
		"a quote across the line's break": {Quote{Text: "go build please"}, "Use MAKE"},
	} {
		var s ShownSession
		s.Open(turns, []Quote{c.q})
		switch {
		case c.found == "" && (len(s.Turns) != 0 || !reflect.DeepEqual(s.Missing, []string{c.q.Text})):
			t.Errorf("%s: %+v", name, s)
		case c.found != "" && (len(s.Turns) != 1 || !strings.HasPrefix(s.Turns[0].Words, c.found) || s.Missing != nil || s.Repeated):
			t.Errorf("%s: %+v", name, s)
		}
	}
	if !cut {
		t.Fatal("the long quote is not cut")
	}
	// Two quotes in one turn show it once, and spellings of one quote are one.
	var s ShownSession
	s.Open(turns, []Quote{{Text: "use make"}, {Text: "go build"}, {Text: "Tabs"}, {Text: "tabs!"}})
	if len(s.Turns) != 1 || len(s.Missing) != 1 || s.Repeated {
		t.Errorf("%+v", s)
	}
	s = ShownSession{}
	if s.Open(append(turns, turns[1]), []Quote{{Text: "use make"}}); len(s.Turns) != 2 || !s.Repeated {
		t.Errorf("a repeated quote: %+v", s)
	}
}

func TestQuotesOf(t *testing.T) {
	long := strings.Repeat("a\n\nb ", 40)
	saved, _ := snapshot.SavedQuote(long)
	r1 := Proposal{Rule: RuleCorrection, Evidence: Evidence{Quotes: []string{"Use tabs", "use tabs."}}}
	cutR1 := Proposal{Rule: RuleCorrection, Evidence: Evidence{Quotes: []string{oneLine(saved)}}}
	fallback := strings.Repeat("x", snapshot.MaxQuoteChars)
	for name, c := range map[string]struct {
		p    Proposal
		f    *model.Facets
		want []Quote
	}{
		"R1 as the session spells it": {r1, &model.Facets{UserCorrections: []string{"Other.", " USE tabs! "}}, []Quote{{Text: "USE tabs!"}}},
		"R1 without facets":           {r1, nil, []Quote{{Text: "Use tabs"}, {Text: "use tabs."}}},
		"R1 no longer in the facets":  {r1, &model.Facets{UserCorrections: []string{"Other."}}, []Quote{{Text: "Use tabs"}, {Text: "use tabs."}}},
		// On one line the saved quote is shorter than the cut.
		"R1 cut over blank lines":          {cutR1, &model.Facets{UserCorrections: []string{long}}, []Quote{{Text: saved, Cut: true}}},
		"R1 as long as the cut, no facets": {Proposal{Rule: RuleCorrection, Evidence: Evidence{Quotes: []string{fallback}}}, nil, []Quote{{Text: fallback, Cut: true}}},
		"R2 has all of the session's":      {Proposal{Rule: RuleFriction}, &model.Facets{UserCorrections: []string{" One. ", " ", "Two."}}, []Quote{{Text: "One."}, {Text: "Two."}}},
		"R2 without facets":                {Proposal{Rule: RuleFriction}, nil, nil},
	} {
		if got := QuotesOf(c.p, c.f); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestNoSessionsSaysWhatToRun(t *testing.T) {
	for want, p := range map[string]Proposal{
		"`weekly-insights coach`":                       {ID: "x", Rule: RuleFriction},
		"`weekly-insights coach --project '/work/a b'`": {ID: "x", Rule: RuleFriction, Project: "/work/a b"},
		"`weekly-insights coach --draft`":               {ID: "x", Rule: RuleDrafted},
	} {
		if err := NoSessions(p); !strings.HasPrefix(err.Error(), "x names no session") || !strings.Contains(err.Error(), "run "+want+" again") {
			t.Errorf("%v", err)
		}
	}
}

// TestShowTextSessions pins the whole text for R1 and for a friction label.
func TestShowTextSessions(t *testing.T) {
	sessions := []ShownSession{
		{ID: "bbbbbbbb-1", Start: "2026-01-08T10:00:00Z", Project: "/work", Facets: true, Label: 2, Detail: "Said it was done.", Read: true, Repeated: true,
			Turns: []failures.Turn{{Words: "Use tabs.\n" + strings.Repeat("t", maxShownRunes), Interrupted: true, Before: []failures.Step{{Said: "Done."}, {Tool: "Bash", Subject: "ls"}}},
				{Words: "Use tabs."}}},
		{ID: "aaaaaaaa-1", Facets: true, Read: true, Missing: []string{"use tabs"}},
		{ID: "cccccccc-1", Start: "2026-01-09", Missing: []string{"use tabs"}},
	}
	turns := "   a quote is in more than one turn here: each is shown\n" +
		"   before it, Claude said:\n      Done.\n   before it, Claude ran Bash:\n      ls\n   you interrupted Claude\n" +
		"   you wrote, time not recorded:\n      Use tabs.\n      " + strings.Repeat("t", maxShownRunes) + "\n" +
		"   Claude had done nothing before this\n   you wrote, time not recorded:\n      Use tabs.\n"
	missing := "   not found word for word in the transcript, as saved:\n      use tabs\n"
	lost := "   no transcript left to read, as saved:\n      use tabs\n"
	tied := "   corrections in this session, not tied to that friction:\n"
	ev := Evidence{Count: 4, SessionIDs: []string{"aaaaaaaa", "bbbbbbbb", "cccccccc"}, Weeks: []WeekCount{{Rate: 0.3}, {Rate: 0.4}}}
	friction := "\nfriction is counted per session, so this lists sessions, not moments\n" +
		"\n1. date not recorded  session aaaaaaaa-1\n   its facets no longer count unverified_claim\n   the extraction noted no detail\n" + tied + missing +
		"\n2. 2026-01-08  session bbbbbbbb-1  in /work\n   what the extraction noted:\n      Said it was done.\n" + tied + turns +
		"\n3. 2026-01-09  session cccccccc-1\n   no facets left to read\n" + lost +
		"\n3 of 3 sessions named in the proposal shown; their facets count unverified_claim 2 times, the proposal "
	for name, c := range map[string]struct {
		p    Proposal
		want string
	}{
		"R1": {Proposal{Rule: RuleCorrection, Evidence: ev}, "\n1. date not recorded  session aaaaaaaa-1\n" + missing +
			"\n2. 2026-01-08  session bbbbbbbb-1  in /work\n" + turns + "\n3. 2026-01-09  session cccccccc-1\n" + lost +
			"\nthe quote is shown in 1 of 4 sessions counted in the proposal\n"},
		"R2": {Proposal{Rule: RuleFriction, Change: frictionRates[0].change, Evidence: ev}, friction + "0.40 a session with facets\n"},
		"M1": {Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFriction, Key: "unverified_claim"}, Evidence: ev}, friction + "4 times\n"},
	} {
		tail := "no transcript left to read for 1 of 3 sessions: cccccccc\nmore than one session starts with bbbbbbbb: each is shown\n"
		out := ShowText(Shown{Proposal: c.p, Sessions: sessions, Lost: []string{"cccccccc"}, Shared: []string{"bbbbbbbb"}})
		if _, got, _ := strings.Cut(out, "change:"); !strings.HasSuffix(got, "\n"+c.want+tail) {
			t.Errorf("%s:\n%s\nwant\n%s", name, out, c.want+tail)
		}
	}
	// A session without corrections has no heading for them, and an edited file
	// without weeks has no rate.
	bare := ShowText(Shown{Proposal: Proposal{Rule: RuleFriction, Change: frictionRates[0].change, Evidence: Evidence{SessionIDs: []string{"a"}}},
		Sessions: []ShownSession{{ID: "a", Start: "2026-01-08", Facets: true, Label: 1, Read: true}}})
	if want := "\n1. 2026-01-08  session a\n   the extraction noted no detail\n" +
		"\n1 of 1 session named in the proposal shown; their facets count unverified_claim 1 time, the proposal 0.00 a session with facets\n"; !strings.HasSuffix(bare, want) {
		t.Errorf("%s", bare)
	}
	if text := ShowText(Shown{Proposal: Proposal{Rule: RuleCorrection}}); strings.Contains(text, "friction") {
		t.Errorf("a correction speaks of friction:\n%s", text)
	}
	// Two sessions with one short ID are one session of the proposal.
	out := ShowText(Shown{Proposal: Proposal{Rule: RuleCorrection, Evidence: Evidence{Count: 1}},
		Sessions: []ShownSession{{ID: "bbbbbbbb-1", Turns: sessions[0].Turns}, {ID: "bbbbbbbb-2", Turns: sessions[0].Turns}}})
	if !strings.Contains(out, "shown in 1 of 1 session counted") {
		t.Errorf("%s", out)
	}
	cut := ShowText(Shown{Proposal: Proposal{Rule: RuleCorrection}, Sessions: []ShownSession{{Turns: []failures.Turn{
		{Before: []failures.Step{{Said: strings.Repeat("s", maxShownRunes+7)}, {Tool: "Bash", Subject: strings.Repeat("c", 2*maxShownRunes)}}}}}}})
	if !strings.Contains(cut, "[... 7 characters left out ...]") || !strings.Contains(cut, strings.Repeat("c", 2*maxShownRunes)) {
		t.Error("what Claude said is not cut, or a command is")
	}
}

// TestShowTextPrintsNoFieldRaw puts an escape with a number of its own in every
// field, so the field that gets one through, or is not printed, is named.
func TestShowTextPrintsNoFieldRaw(t *testing.T) {
	var fields []string
	esc := func(name string) string {
		fields = append(fields, name)
		return fmt.Sprintf("\x1b[%dm", len(fields))
	}
	out := ShowText(Shown{
		Proposal: Proposal{ID: esc("ID"), Rule: esc("rule"), Title: esc("title"), Status: esc("status"),
			Target: TargetProjectClaudeMD, Project: esc("project"), Change: "- " + esc("change") + "\n- " + esc("change, line 2"),
			Evidence: Evidence{Weeks: []WeekCount{{Window: esc("week")}}}},
		Moments: []failures.Moment{
			{Failure: failures.Failure{Tool: esc("tool"), Project: esc("directory")}, SessionID: esc("session"), Subject: esc("subject"),
				Error: esc("error"), Next: failures.Next{Said: esc("said"), Tool: esc("next tool"), Subject: esc("next subject")}},
			{Next: failures.Next{User: esc("user")}},
		},
		Lost: []string{esc("lost")}, Shared: []string{esc("shared")},
	})
	out += ShowText(Shown{
		Proposal: Proposal{Rule: RuleDrafted, Metric: &Metric{Kind: MetricFriction, Key: esc("label")}},
		Sessions: []ShownSession{{ID: esc("session ID"), Start: esc("start"), Project: esc("session directory"), Facets: true, Detail: esc("detail"), Read: true,
			Turns:   []failures.Turn{{Words: esc("words"), Before: []failures.Step{{Said: esc("said before")}, {Tool: esc("tool before"), Subject: esc("subject before")}}}},
			Missing: []string{esc("missing")}}},
	})
	for i, name := range fields {
		if strings.Contains(out, fmt.Sprintf("\x1b[%dm", i+1)) {
			t.Errorf("%s reaches the terminal raw", name)
		}
		if !strings.Contains(out, fmt.Sprintf("\\033[%dm", i+1)) {
			t.Errorf("%s is not spelled out", name)
		}
	}
	for _, r := range out {
		if r != '\n' && unicode.IsControl(r) {
			t.Errorf("control character %q in the output", r)
		}
	}
}

func TestShowTextCutsLongMessages(t *testing.T) {
	long := strings.Repeat("e", maxShownRunes+7)
	for name, n := range map[string]failures.Next{"said": {Said: long}, "user": {User: long}} {
		out := ShowText(Shown{Moments: []failures.Moment{{Next: n}}})
		if strings.Contains(out, long) || !strings.Contains(out, "[... 7 characters left out ...]") {
			t.Errorf("%s is not cut", name)
		}
	}
}

// TestShowTextLeavesOutWhatIsNotThere pins the whole text of a moment with
// nothing but a failure, and of one where Claude only spoke.
func TestShowTextLeavesOutWhatIsNotThere(t *testing.T) {
	const want = `
1. time not recorded  session a
   Claude ran a tool the transcript does not name
   it failed with
   next: nothing, the transcript ends here

2. time not recorded  session b
   Claude ran Edit
   it failed with:
      no
   next, Claude said:
      Sorry.

2 moments shown, 0 counted in the proposal
`
	out := ShowText(Shown{Moments: []failures.Moment{{SessionID: "a"},
		{SessionID: "b", Failure: failures.Failure{Tool: "Edit"}, Error: "no", Next: failures.Next{Said: "Sorry."}}}})
	if !strings.HasSuffix(out, want) {
		t.Errorf("%s", out)
	}
}

func TestShowTextInterrupted(t *testing.T) {
	out := ShowText(Shown{Moments: []failures.Moment{{Next: failures.Next{Interrupted: true}}}})
	if !strings.Contains(out, "   next, you interrupted Claude\n") || strings.Contains(out, "the transcript ends here") {
		t.Errorf("%s", out)
	}
}

// TestShowTextIsSafeAndSaysWhatItCut prints a moment with terminal escapes and
// an over-long error: the escapes are spelled out, the command is whole.
func TestShowTextIsSafeAndSaysWhatItCut(t *testing.T) {
	command := strings.Repeat("c", 3*maxShownRunes)
	out := ShowText(Shown{Proposal: Proposal{ID: "x", Rule: RuleShell}, Moments: []failures.Moment{{
		Failure: failures.Failure{Tool: "Bash"}, SessionID: "s", Subject: command,
		Error: "\x1b[2Jstart\r\n\tindented" + strings.Repeat("e", maxShownRunes) + "end",
	}}})
	for _, want := range []string{command, "\n      \\033[2Jstart\n          indented", "characters left out ...]", "end\n",
		"1. time not recorded  session s\n", "next: nothing, the transcript ends here", "\n1 moment shown, 0 counted"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if strings.ContainsAny(out, "\x1b\r\t") {
		t.Errorf("a control character got through")
	}
}
