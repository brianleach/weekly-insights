package coach

import (
	"fmt"
	"slices"
	"strings"

	"github.com/brianleach/weekly-insights/internal/failures"
)

// maxShownRunes caps an error or a message coach show prints. Commands are
// never cut.
const maxShownRunes = 2000

// MomentMatch says which failed calls p rests on. Only R3, R4 and R5 name the
// sessions of their failed calls; any other proposal is an error.
func MomentMatch(p Proposal) (func(failures.Failure) bool, error) {
	switch p.Rule {
	case RuleHarness, RuleDenied, RuleShell:
		return failureMatch(p.Rule, p.Change, nil)
	}
	return nil, fmt.Errorf("%s is an %s proposal: coach show opens R3, R4 and R5, which name the sessions of the failed calls they count", p.ID, p.Rule)
}

// Shown is what coach show found behind one proposal.
type Shown struct {
	Proposal Proposal
	Moments  []failures.Moment
	// Lost are the sessions with no transcript left to read, and Shared those
	// whose short ID fits more than one transcript.
	Lost, Shared []string
}

// ShowText is the moments behind a proposal, the oldest first. Its text comes
// from a proposals file and from transcripts, so none of it reaches the
// terminal but through Printable.
func ShowText(s Shown) string {
	var b strings.Builder
	p := s.Proposal
	fmt.Fprintf(&b, "[%s] %s %s  (%s)\n", Printable(p.ID), Printable(p.Rule), Printable(p.Title), Printable(p.Status))
	fmt.Fprintf(&b, "   target:   %s\n   evidence: %s\n", Printable(targetLine(p)), Printable(p.Evidence.Summary()))
	for i, l := range strings.Split(strings.TrimRight(p.Change, "\n"), "\n") {
		label := "change:"
		if i > 0 {
			label = ""
		}
		fmt.Fprintf(&b, "   %-9s %s\n", label, Printable(l))
	}
	ms := slices.Clone(s.Moments)
	slices.SortStableFunc(ms, func(a, b failures.Moment) int { return a.At.Compare(b.At) })
	for i, m := range ms {
		at := "time not recorded"
		if !m.At.IsZero() {
			at = m.At.Format("2006-01-02 15:04 UTC")
		}
		fmt.Fprintf(&b, "\n%d. %s  session %s", i+1, at, Printable(m.SessionID))
		if m.Project != "" {
			fmt.Fprintf(&b, "  in %s", Printable(m.Project))
		}
		b.WriteString("\n")
		writeShown(&b, "Claude ran "+toolName(m.Tool), m.Subject)
		writeShown(&b, "it failed with", clip(m.Error))
		n := m.Next
		if n.Interrupted {
			b.WriteString("   next, you interrupted Claude\n")
		}
		if n.Said != "" {
			writeShown(&b, "next, Claude said", clip(n.Said))
		}
		switch {
		case n.Tool != "":
			writeShown(&b, "next, Claude ran "+toolName(n.Tool), n.Subject)
		case n.User != "":
			writeShown(&b, "next, you wrote", clip(n.User))
		case n.Said == "" && !n.Interrupted:
			b.WriteString("   next: nothing, the transcript ends here\n")
		}
	}
	fmt.Fprintf(&b, "\n%s shown, %d counted in the proposal\n", plural(len(ms), "moment", "moments"), p.Evidence.Count)
	if len(s.Lost) > 0 {
		fmt.Fprintf(&b, "no transcript left to read for %d of %s: %s\n", len(s.Lost),
			plural(len(p.Evidence.SessionIDs), "session", "sessions"), Printable(strings.Join(s.Lost, ", ")))
	}
	if len(s.Shared) > 0 {
		fmt.Fprintf(&b, "more than one transcript starts with %s: the moments of each are shown\n", Printable(strings.Join(s.Shared, ", ")))
	}
	return b.String()
}

func toolName(tool string) string {
	if tool == "" {
		return "a tool the transcript does not name"
	}
	return Printable(tool)
}

// writeShown prints text indented under a label.
func writeShown(b *strings.Builder, label, text string) {
	if text == "" {
		fmt.Fprintf(b, "   %s\n", label)
		return
	}
	fmt.Fprintf(b, "   %s:\n", label)
	for _, l := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		l = strings.ReplaceAll(strings.TrimRight(l, "\r"), "\t", "    ")
		b.WriteString(strings.TrimRight("      "+Printable(l), " ") + "\n")
	}
}

// clip keeps the start and the end of a long text and says how much it left
// out.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxShownRunes {
		return s
	}
	half := maxShownRunes / 2
	return fmt.Sprintf("%s\n[... %d characters left out ...]\n%s", string(r[:half]), len(r)-2*half, string(r[len(r)-half:]))
}
