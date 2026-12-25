package coach

import (
	"strings"
	"testing"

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
