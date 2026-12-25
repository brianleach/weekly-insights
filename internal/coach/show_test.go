package coach

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/brianleach/weekly-insights/internal/failures"
)

func TestMomentMatch(t *testing.T) {
	denied := failures.Failure{Class: failures.ClassClassifierDenied, Tool: "Bash", Command: "cd /w && git status -s"}
	hook := failures.Failure{Class: failures.ClassHookBlocked, Detail: "hooks/guard.sh"}
	for name, c := range map[string]struct {
		p       Proposal
		yes, no failures.Failure
	}{
		"allow rule":  {Proposal{Rule: RuleDenied, Change: "Bash(git status:*)"}, denied, hook},
		"denied note": {Proposal{Rule: RuleDenied, Change: "- Run `git status` as one plain command."}, denied, hook},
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
		"correction": {Proposal{ID: "x", Rule: RuleCorrection}, "x is an R1 proposal: coach show opens R3, R4 and R5"},
		"friction":   {Proposal{ID: "x", Rule: RuleFriction}, "x is an R2 proposal: coach show opens R3, R4 and R5"},
		// A draft saves no session IDs, so nothing could be found for it.
		"drafted for failures": {Proposal{ID: "x", Rule: RuleDrafted, Metric: &Metric{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}},
			"x is an M1 proposal: coach show opens R3, R4 and R5"},
		"unknown text": {Proposal{Rule: RuleShell, Change: "- Be good."}, "no known signature"},
	} {
		if _, err := MomentMatch(c.p); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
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
