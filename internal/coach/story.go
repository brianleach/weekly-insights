package coach

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// The kinds of event in one fix's story.
const (
	EventProposed = "proposed"
	EventApplied  = "applied"
	EventReworded = "reworded"
	EventReverted = "reverted"
	EventChecked  = "checked"
)

// Event is one thing that happened to a fix.
type Event struct {
	// At is when it happened, as RFC 3339, or the window label for a proposed
	// week. It is empty when the record kept no time.
	At   string `json:"at"`
	Kind string `json:"kind"`
	// Label is the window whose proposals an apply or a rewording came from.
	Label string `json:"label,omitempty"`
	// ByHand says a rewording took over words a person wrote in the file.
	ByHand bool `json:"by_hand,omitempty"`
	// Verdict is the line of checks.jsonl, for a check.
	Verdict *Verdict `json:"verdict,omitempty"`
}

// Story is one fix's history and everything that happened to it, oldest
// first.
type Story struct {
	FixHistory
	// Project is the project directory of a project fix.
	Project string  `json:"project,omitempty"`
	Events  []Event `json:"events"`
	// ChecksOutside counts the lines of checks.jsonl for this ID that fall in
	// no episode, and so are not among the events.
	ChecksOutside int `json:"checks_outside,omitempty"`
}

// BuildStory is the story of the fix with the given ID, from the same
// records, verdicts and proposed weeks BuildHistory reads, or false when no
// record has the ID. It is pure. A proposed week is listed only when the fix
// was not applied in it, as WeeksIgnored counts them, and stands before the
// first apply or rewording that came from a later week. Every check inside an
// episode is listed, however many say the same.
func BuildStory(recs []Record, verdicts []Verdict, proposed map[string][]string, id string) (Story, bool) {
	var rs []Record
	for _, r := range recs {
		if r.ID == id {
			rs = append(rs, r)
		}
	}
	f, ok := BuildHistory(rs, verdicts, proposed).ByID(id)
	if !ok {
		return Story{}, false
	}
	s := Story{FixHistory: f, Events: []Event{}}
	sortRecords(rs)

	type timed struct {
		Event
		at time.Time
		// opens is the episode the event opened, or -1.
		opens int
	}
	var line []timed
	opened := 0
	for _, r := range rs {
		if r.Project != "" {
			s.Project = r.Project
		}
		e := timed{at: recordTime(r), opens: -1}
		switch {
		case r.Action == ActionApplied && r.AppliedAt != nil:
			e.Event = Event{Kind: EventApplied, Label: r.Label}
			e.opens, opened = opened, opened+1
		case r.Action == ActionReworded && r.RewordedAt != nil:
			e.Event = Event{Kind: EventReworded, Label: r.Label, ByHand: r.ByHand}
			e.opens, opened = opened, opened+1
		case r.Action == ActionReverted:
			e.Event = Event{Kind: EventReverted}
		default:
			continue
		}
		if !e.at.IsZero() {
			e.At = e.at.UTC().Format(time.RFC3339)
		}
		line = append(line, e)
	}
	var checks []Verdict
	for _, v := range verdicts {
		if v.ID != id {
			continue
		}
		if !slices.ContainsFunc(f.Episodes, func(e Episode) bool { return e.holds(v.CheckedAt) }) {
			s.ChecksOutside++
			continue
		}
		checks = append(checks, v)
	}
	sort.SliceStable(checks, func(i, j int) bool { return laterVerdict(checks[j], checks[i]) })
	for _, v := range checks {
		v := v
		line = append(line, timed{Event: Event{At: v.CheckedAt.UTC().Format(time.RFC3339), Kind: EventChecked, Verdict: &v},
			at: v.CheckedAt, opens: -1})
	}
	// A record of the same moment comes before a check: the check is in the
	// episode that moment opened, as episodes reads it.
	sort.SliceStable(line, func(i, j int) bool { return line[i].at.Before(line[j].at) })

	var ignored []string
	for _, l := range f.WeeksProposed {
		if !openAt(f.Episodes, l) {
			ignored = append(ignored, l)
		}
	}
	for _, e := range line {
		if e.opens >= 0 && e.opens < len(f.Episodes) {
			start := f.Episodes[e.opens].start()
			for len(ignored) > 0 && ignored[0] < start {
				s.Events = append(s.Events, Event{At: ignored[0], Kind: EventProposed})
				ignored = ignored[1:]
			}
		}
		s.Events = append(s.Events, e.Event)
	}
	for _, l := range ignored {
		s.Events = append(s.Events, Event{At: l, Kind: EventProposed})
	}
	return s, true
}

// holds says whether a check at t judged the words of this episode.
func (e Episode) holds(t time.Time) bool {
	return !t.Before(e.AppliedAt) && (e.ClosedAt == nil || t.Before(*e.ClosedAt))
}

// start is the window label the episode counts from, as openAt reads it.
func (e Episode) start() string {
	if e.Label != "" {
		return e.Label
	}
	return e.AppliedAt.Format("2006-01-02")
}

// State is what the fix is now, as the head line of its story says it.
func (s Story) State() string { return s.state() }

// state is what the fix is now: reverted, or applied with its last outcome.
func (s Story) state() string {
	n := len(s.Episodes)
	if n == 0 {
		return "never applied"
	}
	switch last := s.Episodes[n-1]; {
	case last.Outcome == OutcomeReverted:
		return "reverted"
	case last.Outcome == OutcomeUnchecked:
		return "applied, not checked yet"
	default:
		return "applied, " + last.Outcome
	}
}

// Day is the date of an event's time, or its label for a proposed week.
func (e Event) Day() string {
	if e.At == "" {
		return "(no date recorded)"
	}
	if t, err := time.Parse(time.RFC3339, e.At); err == nil {
		return t.Format("2006-01-02")
	}
	return Printable(e.At)
}

// SavedWeekNote is what a check says when its count is a saved week's.
const SavedWeekNote = "from the saved week"

// LatestWindow is the latest window a check judged: its label and what
// stands for it, a count, a rate, or a word where the window was not counted
// whole. A check that judged no window has the value "-" and false.
func (v Verdict) LatestWindow() (label, value string, ok bool) {
	n := len(v.After)
	if n == 0 {
		return "", "-", false
	}
	return v.After[n-1].Window, v.afterValue(v.After[n-1]), true
}

// checkedText is a check's cells after its date: the outcome, the baseline
// and the latest window after it, and the reason. A line with neither count
// has no counts cell, and one written by a version that kept no gap word or
// saved labels prints what it has.
func checkedText(v Verdict) string {
	parts := []string{Printable(v.Outcome)}
	if v.Before != nil || len(v.After) > 0 {
		_, after, _ := v.LatestWindow()
		// The reason says so itself whenever check wrote one for a saved week.
		if n := len(v.After); n > 0 && slices.Contains(v.Saved, v.After[n-1].Window) && !strings.Contains(v.Reason, SavedWeekNote) {
			after += " " + SavedWeekNote
		}
		parts = append(parts, v.beforeText()+" to "+Printable(after))
	}
	if v.Reason != "" {
		parts = append(parts, Printable(v.Reason))
	}
	return strings.Join(parts, "  ")
}

// StoryText is what coach history <id> prints: a head line, then one line
// per event.
func StoryText(s Story) string {
	var b strings.Builder
	title := s.Title
	if title == "" {
		title = "-"
	}
	fmt.Fprintf(&b, "%s  %s  %s  %s  %s\n", Printable(s.ID), Printable(s.Rule), Printable(title), Printable(s.Kind), s.state())
	for _, e := range s.Events {
		switch e.Kind {
		case EventProposed:
			fmt.Fprintf(&b, "proposed %s\n", e.Day())
		case EventApplied:
			fmt.Fprintf(&b, "applied %s", e.Day())
			if e.Label != "" {
				fmt.Fprintf(&b, " (from %s)", Printable(e.Label))
			}
			b.WriteString("\n")
		case EventReworded:
			fmt.Fprintf(&b, "reworded %s", e.Day())
			if e.ByHand {
				b.WriteString(" by hand")
			}
			b.WriteString("\n")
		case EventReverted:
			fmt.Fprintf(&b, "reverted %s\n", e.Day())
		case EventChecked:
			fmt.Fprintf(&b, "checked %s  %s\n", e.Day(), checkedText(*e.Verdict))
		}
	}
	if s.ChecksOutside > 0 {
		fmt.Fprintf(&b, "%s while it was not applied: not shown\n", plural(s.ChecksOutside, "check", "checks"))
	}
	return b.String()
}
