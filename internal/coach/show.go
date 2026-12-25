package coach

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// maxShownRunes caps an error or a message coach show prints. Commands and the
// turn a correction is in are never cut.
const maxShownRunes = 2000

// MomentMatch says which failed calls p rests on: those of R3, R4 and R5, and
// of a fix drafted for a kind of failure. For any other proposal it is an
// error.
func MomentMatch(p Proposal) (func(failures.Failure) bool, error) {
	return failureMatch(p.Rule, p.Change, p.Metric)
}

// FrictionLabel is the friction label p answers, for R2 and for a fix drafted
// for a kind of friction, and "" for any other proposal.
func FrictionLabel(p Proposal) (string, error) {
	switch {
	case p.Rule == RuleFriction:
		for _, fr := range frictionRates {
			if fold(fr.change) == fold(p.Change) {
				return fr.label, nil
			}
		}
		return "", errors.New("the change matches no watched friction rate")
	case p.Rule == RuleDrafted && p.Metric != nil && p.Metric.Kind == MetricFriction:
		return p.Metric.Key, nil
	}
	return "", nil
}

// NoSessions is the error for a proposal whose evidence names no session.
func NoSessions(p Proposal) error {
	again := "weekly-insights coach"
	if p.Project != "" {
		again += " --project " + ShellQuote(p.Project)
	}
	if p.Rule == RuleDrafted {
		again += " --draft"
	}
	return fmt.Errorf("%s names no session: the file was saved before the coach kept them for %s, or no session of the window counts toward it any more; run `%s` again",
		p.ID, p.Rule, again)
}

// Quote is a saved correction to look for in a transcript.
type Quote struct {
	Text string
	// Cut says the saved text ends mid-sentence, maybe mid-word.
	Cut bool
}

// QuotesOf is the corrections to look for in one session. For R1 they are the
// proposal's quotes, as f, the session's own facets, spells them when it still
// holds them; for any other proposal they are all of f's corrections. f may be
// nil.
func QuotesOf(p Proposal, f *model.Facets) []Quote {
	var out []Quote
	if p.Rule != RuleCorrection {
		if f != nil {
			for _, q := range f.UserCorrections {
				if q = strings.TrimSpace(q); q != "" {
					out = append(out, Quote{Text: q})
				}
			}
		}
		return out
	}
	keys := map[string]bool{}
	for _, q := range p.Evidence.Quotes {
		keys[fold(q)] = true
	}
	if f != nil {
		for _, q := range f.UserCorrections {
			if saved, cut := snapshot.SavedQuote(q); keys[fold(saved)] {
				out = append(out, Quote{Text: saved, Cut: cut})
			}
		}
	}
	if len(out) == 0 {
		for _, q := range p.Evidence.Quotes {
			out = append(out, Quote{Text: q, Cut: utf8.RuneCountInString(q) >= snapshot.MaxQuoteChars})
		}
	}
	return out
}

// ShownSession is one session behind a proposal that counts sessions: R1, R2
// and a fix drafted for a kind of friction.
type ShownSession struct {
	ID string
	// Start is when it began, as recorded, and Project its directory.
	Start, Project string
	// Facets says its facets could be read. Label is how often they count the
	// proposal's friction label and Detail what the extraction noted.
	Facets bool
	Label  int
	Detail string
	// Read says its transcript could be read. Turns are the user's turns that
	// hold a quote, and Missing the quotes no turn holds.
	Read    bool
	Turns   []failures.Turn
	Missing []string
	// Repeated says one quote is in more than one turn.
	Repeated bool
}

// Open sorts the quotes into the turns that hold them and those no turn holds.
// They are compared as R1 compares quotes, and only whole words count, so that
// "no" is not found in "know". A quote that was cut may end inside a word.
func (s *ShownSession) Open(turns []failures.Turn, quotes []Quote) {
	folded := make([]string, len(turns))
	for i, t := range turns {
		folded[i] = " " + fold(t.Words) + " "
	}
	holds := make([]bool, len(turns))
	seen := map[string]bool{}
	for _, q := range quotes {
		key := fold(q.Text)
		if seen[key] {
			continue
		}
		seen[key] = true
		want := " " + key
		if !q.Cut {
			want += " "
		}
		n := 0
		for i := range turns {
			// A quote without a word would be in every turn.
			if key != "" && strings.Contains(folded[i], want) {
				holds[i] = true
				n++
			}
		}
		if n == 0 {
			s.Missing = append(s.Missing, q.Text)
		}
		s.Repeated = s.Repeated || n > 1
	}
	for i, t := range turns {
		if holds[i] {
			s.Turns = append(s.Turns, t)
		}
	}
}

// Shown is what coach show found behind one proposal.
type Shown struct {
	Proposal Proposal
	Moments  []failures.Moment
	// Sessions is set instead of Moments for a proposal that counts sessions.
	Sessions []ShownSession
	// Lost are the sessions with no transcript left to read, and Shared those
	// whose short ID fits more than one transcript.
	Lost, Shared []string
}

// ShowText is the moments or sessions behind a proposal, the oldest first. Its
// text comes from a proposals file, from facets and from transcripts, so none
// of it reaches the terminal but through Printable.
func ShowText(s Shown) string {
	var b strings.Builder
	p := s.Proposal
	fmt.Fprintf(&b, "[%s] %s %s  (%s)\n", Printable(p.ID), Printable(p.Rule), Printable(p.Title), Printable(p.StatusText()))
	fmt.Fprintf(&b, "   target:   %s\n   evidence: %s\n", Printable(targetLine(p)), Printable(p.Evidence.Summary()))
	writeChange(&b, p.words())
	shared := "more than one transcript starts with %s: the moments of each are shown\n"
	label, _ := FrictionLabel(p)
	if label != "" || p.Rule == RuleCorrection {
		shared = "more than one session starts with %s: each is shown\n"
		writeSessions(&b, s, label)
	} else {
		writeMoments(&b, s.Moments)
		fmt.Fprintf(&b, "\n%s shown, %d counted in the proposal\n", plural(len(s.Moments), "moment", "moments"), p.Evidence.Count)
	}
	if len(s.Lost) > 0 {
		b.WriteString(lostText(s.Lost, len(p.Evidence.SessionIDs)))
	}
	if len(s.Shared) > 0 {
		fmt.Fprintf(&b, shared, Printable(strings.Join(s.Shared, ", ")))
	}
	return b.String()
}

func writeChange(b *strings.Builder, change string) {
	for i, l := range strings.Split(strings.TrimRight(change, "\n"), "\n") {
		label := "change:"
		if i > 0 {
			label = ""
		}
		fmt.Fprintf(b, "   %-9s %s\n", label, Printable(l))
	}
}

func lostText(lost []string, of int) string {
	return fmt.Sprintf("no transcript left to read for %d of %s: %s\n", len(lost), plural(of, "session", "sessions"), Printable(strings.Join(lost, ", ")))
}

const frictionNote = "friction is counted per session, so this lists sessions, not moments\n"

// writeSessions prints the sessions of a proposal that counts sessions. label
// is its friction label, empty for R1.
func writeSessions(b *strings.Builder, s Shown, label string) {
	p := s.Proposal
	if label != "" {
		b.WriteString("\n" + frictionNote)
	}
	shown, quoted, counted := writeSessionList(b, s.Sessions, label)
	if label == "" {
		fmt.Fprintf(b, "\nthe quote is shown in %d of %s counted in the proposal\n", quoted, plural(p.Evidence.Count, "session", "sessions"))
		return
	}
	fmt.Fprintf(b, "\n%d of %s named in the proposal shown; their facets count %s %s, ", shown,
		plural(len(p.Evidence.SessionIDs), "session", "sessions"), Printable(label), plural(counted, "time", "times"))
	if p.Rule == RuleDrafted {
		fmt.Fprintf(b, "the proposal %s\n", plural(p.Evidence.Count, "time", "times"))
		return
	}
	rate := 0.0
	if n := len(p.Evidence.Weeks); n > 0 {
		rate = p.Evidence.Weeks[n-1].Rate
	}
	fmt.Fprintf(b, "the proposal %.2f a session with facets\n", rate)
}

// writeSessionList prints sessions, the oldest first. It returns how many
// there are, in how many a quote was found, and how often their facets count
// label. Sessions with one short ID are one, as the coach counts them.
func writeSessionList(b *strings.Builder, sessions []ShownSession, label string) (n, withQuote, labels int) {
	ss := slices.Clone(sessions)
	slices.SortStableFunc(ss, func(a, b ShownSession) int { return strings.Compare(a.Start, b.Start) })
	shown, quoted := map[string]bool{}, map[string]bool{}
	for i, x := range ss {
		shown[snapshot.ShortID(x.ID)] = true
		if len(x.Turns) > 0 {
			quoted[snapshot.ShortID(x.ID)] = true
		}
		labels += x.Label
		date, _, _ := strings.Cut(x.Start, "T")
		if date == "" {
			date = "date not recorded"
		}
		writeEntry(b, i+1, date, x.ID, x.Project)
		if label != "" {
			writeFriction(b, x, label)
		}
		writeTurns(b, x)
	}
	return len(shown), len(quoted), labels
}

// writeEntry opens a numbered moment or session.
func writeEntry(b *strings.Builder, n int, at, session, project string) {
	fmt.Fprintf(b, "\n%d. %s  session %s", n, Printable(at), Printable(session))
	if project != "" {
		fmt.Fprintf(b, "  in %s", Printable(project))
	}
	b.WriteString("\n")
}

// writeFriction prints what a session's facets say. The detail carries no
// label, so it is not said to be about this one.
func writeFriction(b *strings.Builder, x ShownSession, label string) {
	switch {
	case !x.Facets:
		b.WriteString("   no facets left to read\n")
		return
	case x.Label == 0:
		fmt.Fprintf(b, "   its facets no longer count %s\n", Printable(label))
	}
	if x.Detail == "" {
		b.WriteString("   the extraction noted no detail\n")
	} else {
		writeShown(b, "what the extraction noted", x.Detail)
	}
	if len(x.Turns)+len(x.Missing) > 0 {
		b.WriteString("   corrections in this session, not tied to that friction:\n")
	}
}

// writeTurns prints the turns that hold a quote, each after what Claude did
// before it, then the quotes no turn holds.
func writeTurns(b *strings.Builder, x ShownSession) {
	if x.Repeated {
		b.WriteString("   a quote is in more than one turn here: each is shown\n")
	}
	for _, t := range x.Turns {
		if len(t.Before) == 0 {
			b.WriteString("   Claude had done nothing before this\n")
		}
		for _, st := range t.Before {
			if st.Said != "" {
				writeShown(b, "before it, Claude said", clip(st.Said))
			} else {
				writeShown(b, "before it, Claude ran "+toolName(st.Tool), st.Subject)
			}
		}
		if t.Interrupted {
			b.WriteString("   you interrupted Claude\n")
		}
		writeShown(b, "you wrote, "+timeText(t.At), t.Words)
	}
	for _, q := range x.Missing {
		label := "not found in the turns read, as saved"
		if !x.Read {
			label = "no transcript left to read, as saved"
		}
		writeShown(b, label, q)
	}
}

func timeText(at time.Time) string {
	if at.IsZero() {
		return "time not recorded"
	}
	return at.Format("2006-01-02 15:04 UTC")
}

// writeMoments prints failed calls, the oldest first.
func writeMoments(b *strings.Builder, moments []failures.Moment) {
	ms := slices.Clone(moments)
	slices.SortStableFunc(ms, func(a, b failures.Moment) int { return a.At.Compare(b.At) })
	for i, m := range ms {
		writeEntry(b, i+1, timeText(m.At), m.SessionID, m.Project)
		writeShown(b, "Claude ran "+toolName(m.Tool), m.Subject)
		writeShown(b, "it failed with", clip(m.Error))
		n := m.Next
		if n.Interrupted {
			b.WriteString("   next, you interrupted Claude\n")
		}
		if n.Said != "" {
			writeShown(b, "next, Claude said", clip(n.Said))
		}
		switch {
		case n.Tool != "":
			writeShown(b, "next, Claude ran "+toolName(n.Tool), n.Subject)
		case n.User != "":
			writeShown(b, "next, you wrote", clip(n.User))
		case n.Said == "" && !n.Interrupted:
			b.WriteString("   next: nothing, the transcript ends here\n")
		}
	}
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
