package coach

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
)

// AppliedFix is the latest apply or rewording of id, global or, with project, of that
// project. A fix never applied, or reverted since, is an error that says which.
func AppliedFix(reportsDir, project, id string) (Record, error) {
	recs, err := allRecords(reportsDir)
	if err != nil {
		return Record{}, err
	}
	var own []Record
	var elsewhere *Record
	for i, r := range recs {
		switch {
		case r.ID != id:
		case r.Project == project:
			own = append(own, r)
		default:
			elsewhere = &recs[i]
		}
	}
	if active := Active(own); len(active) > 0 {
		return active[0], nil
	}
	switch {
	case len(own) > 0:
		when := ""
		if at := own[len(own)-1].RevertedAt; at != nil {
			when = " on " + at.Format("2006-01-02")
		}
		return Record{}, fmt.Errorf("%s was reverted%s, so nothing after it is about this fix", id, when)
	case elsewhere != nil && elsewhere.Project != "":
		return Record{}, fmt.Errorf("%s is a fix for a project: add --project %s", id, ShellQuote(elsewhere.Project))
	case elsewhere != nil:
		return Record{}, fmt.Errorf("%s is a global fix: leave out --project", id)
	}
	if yours, err := isYours(reportsDir, id); err != nil {
		return Record{}, err
	} else if yours {
		return Record{}, fmt.Errorf("coach show --after is for fixes only: %s is your own line, and coach check gives its verdict", id)
	}
	if project != "" {
		return Record{}, fmt.Errorf("%s was never applied to %s", id, project)
	}
	return Record{}, fmt.Errorf("%s was never applied", id)
}

// GroupKind says which days an AfterGroup covers.
type GroupKind int

const (
	// GroupJudged is a window coach check judges the fix on.
	GroupJudged GroupKind = iota
	// GroupBetween is days before or between those windows, in none of them.
	GroupBetween
	// GroupOpen is the days since the last of them.
	GroupOpen
	// GroupRanOn is what sessions begun before the apply did after it.
	GroupRanOn
)

// AfterGroup is what happened in one stretch of days after a fix was applied.
type AfterGroup struct {
	Kind       GroupKind
	Start, End time.Time
	// Sessions is how many the stretch has, Read how many of their transcripts
	// could be read, and Facets how many have facets.
	Sessions, Read, Facets int
	// Count is what coach check counts for a judged window, and Rate the
	// friction rate of the facets on disk now.
	Count *WeekCount
	Rate  float64
	// Gap is the word coach check shows in place of Count, for a window of a
	// project with sessions or transcripts gone and no saved numbers.
	Gap string

	Moments []failures.Moment
	// Repeats is set instead of Moments for a fix that counts sessions.
	Repeats []ShownSession
	// Lost are the short IDs of sessions with nothing left to read.
	Lost []string
}

// After is what coach show --after found.
type After struct {
	Record  Record
	Present bool
	// Gone is why the fix is not in its file any more.
	Gone string
	// Verdict is the latest since the apply, nil when there is none.
	Verdict *Verdict
	Groups  []AfterGroup
}

// AfterText is what still happened after a fix, in the order of its groups. It
// goes through Printable for the reason ShowText does.
func AfterText(a After) string {
	var b strings.Builder
	r := a.Record
	fmt.Fprintf(&b, "[%s] %s %s\n   applied:  %s\n", Printable(r.ID), Printable(r.Rule), Printable(r.Title), timeText(r.AppliedAt.UTC()))
	if r.RewordedAt != nil {
		fmt.Fprintf(&b, "   reworded: %s, and what follows is since then\n", timeText(r.RewordedAt.UTC()))
	}
	fmt.Fprintf(&b, "   file:     %s\n", Printable(r.Target))
	if a.Present {
		b.WriteString("   in place: yes\n")
	} else {
		fmt.Fprintf(&b, "   in place: no, %s\n", Printable(a.Gone))
	}
	writeChange(&b, r.Change)
	if v := a.Verdict; v != nil {
		fmt.Fprintf(&b, "   verdict:  %s, %s (coach check, %s)\n", Printable(v.Outcome), Printable(v.Reason), timeText(v.CheckedAt.UTC()))
	} else {
		b.WriteString("   verdict:  none since it was applied; coach check gives one\n")
	}
	label, _ := FrictionLabel(r.Proposal())
	if label != "" {
		b.WriteString("\n" + frictionNote)
	}
	for _, g := range a.Groups {
		writeGroup(&b, a, g, label)
	}
	return b.String()
}

// Proposal is the part of the fix's proposal that says what it counts.
func (r Record) Proposal() Proposal {
	return Proposal{Rule: r.Rule, Change: r.measured(), Metric: r.Metric}
}

func writeGroup(b *strings.Builder, a After, g AfterGroup, label string) {
	what := map[GroupKind]string{
		GroupJudged:  "judged by coach check",
		GroupBetween: "not judged: in no window coach check compares",
		GroupOpen:    "not judged yet",
		GroupRanOn:   "not judged: sessions that began before the fix, after it was applied",
	}[g.Kind]
	fmt.Fprintf(b, "\n== %s .. %s, %s\n", timeText(g.Start), timeText(g.End), what)
	r := a.Record
	correction := r.Rule == RuleCorrection
	var partly []string
	if g.Kind != GroupRanOn {
		sessions := plural(g.Sessions, "session", "sessions")
		none := ""
		switch {
		case g.Sessions == 0:
			none = "no session of these days is on record"
		case label == "" && g.Read == 0:
			none = "none of its " + sessions + " could be read"
		case (label != "" || correction) && g.Facets == 0:
			none = "none of its " + sessions + " has facets, which weekly-insights extract makes"
		}
		if none != "" {
			fmt.Fprintf(b, "   cannot be shown: %s\n", none)
			switch {
			case g.Gap != "":
				fmt.Fprintf(b, "   coach check has no count here: %s\n", g.Gap)
			case g.Count != nil:
				fmt.Fprintf(b, "   coach check counts %s here\n", a.countText(*g.Count))
			}
			a.writeEarlier(b, g)
			return
		}
		if label == "" {
			fmt.Fprintf(b, "   transcripts read for %d of %s\n", g.Read, sessions)
			if g.Read < g.Sessions {
				partly = append(partly, fmt.Sprintf("%d of %s read", g.Read, sessions))
			}
		}
		if label != "" || correction {
			fmt.Fprintf(b, "   facets found for %d of %s\n", g.Facets, sessions)
			if g.Facets < g.Sessions {
				partly = append(partly, fmt.Sprintf("%d of %s have facets", g.Facets, sessions))
			}
		}
	}
	// The list goes under its count.
	var list strings.Builder
	found, agree := "", true
	switch {
	case label != "":
		n, _, labels := writeSessionList(&list, g.Repeats, label)
		found = fmt.Sprintf("%s, their facets count %s %s: %s a session with facets", plural(n, "session", "sessions"),
			Printable(label), plural(labels, "time", "times"), num(g.Rate))
		agree = g.Count == nil || g.Count.Rate == g.Rate
	case correction:
		_, quoted, _ := writeSessionList(&list, g.Repeats, "")
		found = "the correction is shown in " + plural(quoted, "session", "sessions")
		agree = g.Count == nil || g.Count.Count == quoted
	default:
		writeMoments(&list, g.Moments)
		found = plural(len(g.Moments), "moment", "moments")
		agree = g.Count == nil || g.Count.Count == len(g.Moments)
	}
	// On the line of the count, so that a 0 from half the files does not read as
	// a quiet week.
	if len(partly) > 0 {
		found += " (" + strings.Join(partly, ", ") + ")"
	}
	switch {
	case g.Gap != "":
		found, agree = found+"; coach check has no count: "+g.Gap, true
	case g.Count != nil:
		found += "; coach check counts " + a.countText(*g.Count)
	}
	fmt.Fprintf(b, "   %s\n", found)
	if !agree {
		b.WriteString("   these do not agree: a file is gone or changed since the count, or a quote is not in the turns read\n")
	}
	a.writeEarlier(b, g)
	b.WriteString(list.String())
	if len(g.Lost) > 0 {
		b.WriteString("\n" + lostText(g.Lost, g.Sessions))
	}
}

// countText is a window's count, or its rate for a fix judged on one.
func (a After) countText(w WeekCount) string {
	return Verdict{Rule: a.Record.Rule, Metric: a.Record.Metric}.value(w)
}

// writeEarlier says when the verdict on record counted something else for the
// window, as it did when its transcripts were still there.
func (a After) writeEarlier(b *strings.Builder, g AfterGroup) {
	if g.Count == nil || a.Verdict == nil {
		return
	}
	i := slices.IndexFunc(a.Verdict.After, func(w WeekCount) bool { return w.Window == g.Count.Window })
	if i < 0 || a.countText(a.Verdict.After[i]) == a.countText(*g.Count) {
		return
	}
	fmt.Fprintf(b, "   the verdict above counted %s here: files are gone or changed since\n", a.countText(a.Verdict.After[i]))
}
