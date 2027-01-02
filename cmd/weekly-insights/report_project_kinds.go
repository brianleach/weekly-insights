package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

const (
	noFacets    = "no facets"
	unknownKind = "(not known to this version)"
	// deniedKind is the avoidable calls that no saved name stands for, written as
	// the saved names are.
	deniedKind = failures.ClassClassifierDenied + "/denied_command"
)

// frictionWords says in plain words what each friction label is that
// coach.Problems has no words for.
var frictionWords = map[string]string{
	taxonomy.FrictionMisunderstood:      "took your request to mean something else",
	taxonomy.FrictionWrongApproach:      "went at the task the wrong way",
	taxonomy.FrictionBuggyCode:          "wrote code that did not work",
	taxonomy.FrictionWrongLocation:      "worked on the wrong file or in the wrong place",
	taxonomy.FrictionExcessiveChanges:   "changed more than the task needed",
	taxonomy.FrictionIncompleteWork:     "left the task unfinished",
	taxonomy.FrictionUserRejected:       "wanted to do something that you rejected",
	taxonomy.FrictionUserStoppedEarly:   "was stopped by you before it was done",
	taxonomy.FrictionBlocked:            "was blocked and could not go on",
	taxonomy.FrictionToolFailed:         "used a tool that failed",
	taxonomy.FrictionExternalIssue:      "was held up by something outside the session",
	taxonomy.FrictionContextLoss:        "lost track of what was said or done before",
	taxonomy.FrictionSlowVerbose:        "was slow or wrote too much",
	taxonomy.FrictionUnclearExplanation: "explained something in a way that was not clear",
	taxonomy.FrictionUserUnclear:        "worked from a request that was not clear",
	taxonomy.FrictionOther:              "ran into something that no other label fits",
}

// kindName is what a kind is called, and in plain words what it is.
type kindName struct{ name, words string }

// kindNames are the kinds this version counts: the avoidable failed calls by
// the name a saved week has for them, and the friction by its label.
func kindNames() (calls, friction map[string]kindName) {
	calls = map[string]kindName{deniedKind: {"denied_command", "ran a compound command that the permission classifier denied"}}
	friction = map[string]kindName{}
	for label, words := range frictionWords {
		friction[label] = kindName{label, words}
	}
	for _, p := range coach.Problems() {
		switch k := (kindName{p.Name, p.Words}); p.Rule {
		case coach.RuleHarness:
			calls[failures.ClassHarnessRule+"/"+p.Name] = k
		case coach.RuleShell:
			calls[failures.ClassShellError+"/"+p.Name] = k
		case coach.RuleFriction:
			friction[p.Name] = k
		}
	}
	return calls, friction
}

// kindWeek is what one saved week holds for one table: how often each kind was
// counted and in how many sessions, or the word for why it was not.
type kindWeek struct {
	label    string
	word     string
	counts   map[string]int
	sessions int
}

// cell is a kind in this week. A week with a word has no sessions, and only a damaged file holds less than none.
func (w kindWeek) cell(kind string) string {
	n := w.counts[kind]
	if w.word != "" || n < 0 {
		return w.rateCell(kind)
	}
	return fmt.Sprintf("%s (%d in %d)", w.rateCell(kind), n, w.sessions)
}

// rateCell is the rate of a kind in this week, or the word or dash for why it
// has none.
func (w kindWeek) rateCell(kind string) string {
	switch r := w.rate(kind); {
	case w.word != "":
		return w.word
	case w.counts[kind] < 0:
		return notKnown
	case r < 0:
		return "-"
	default:
		return fmt.Sprintf("%.2f", r)
	}
}

// rate is a kind per session, and -1 where there is no such rate.
func (w kindWeek) rate(kind string) float64 {
	if n := w.counts[kind]; n >= 0 && w.sessions >= minRankedSessions {
		return float64(n) / float64(w.sessions)
	}
	return -1
}

// projectKinds is what went wrong in dir in the saved weeks of h, the history of
// dir in snaps, which has at least one.
func projectKinds(snaps []snapshot.Snapshot, dir string, h report.ProjectHistory) report.ProjectKinds {
	weeks, under := projectWeeks(snaps, dir)
	calls, friction, sources := kindWeeks(weeks, under)
	k := report.ProjectKinds{ProjectHistory: h, Latest: weeks[len(weeks)-1].Window.Label,
		MixedSources: len(sources) > 1, Coach: "weekly-insights coach --project " + coach.ShellQuote(dir)}
	if len(weeks) > 1 {
		k.Before = weeks[len(weeks)-2].Window.Label
	}
	callNames, frictionNames := kindNames()
	k.Calls, k.Friction = kindTable(calls, callNames), kindTable(friction, frictionNames)
	return k
}

// kindWeeks is what each of weeks holds for the recorded paths that under picks,
// for both tables, and the sources their facets are from.
func kindWeeks(weeks []snapshot.Snapshot, under func(path string) bool) (calls, friction []kindWeek, sources map[string]bool) {
	sources = map[string]bool{}
	for _, s := range weeks {
		c := addUp(s.ByProject, under)
		// The words for a week without numbers are those of the history.
		row, _ := projectWeek(s, under)
		call := kindWeek{label: s.Window.Label, counts: c.Known, sessions: c.TranscriptsRead}
		rest := c.Avoidable
		for _, n := range c.Known {
			rest -= n
		}
		c.Known[deniedKind] += rest
		if c.TranscriptsRead == 0 {
			call.word = row.Avoidable
		}
		calls = append(calls, call)

		f := kindWeek{label: s.Window.Label, counts: c.Friction}
		for source, n := range c.FacetSource {
			f.sessions += n
			if n > 0 {
				sources[source] = true
			}
		}
		switch {
		case c.Sessions == 0:
			f.word = row.Avoidable
		case f.sessions <= 0:
			f.word = noFacets
		}
		friction = append(friction, f)
	}
	return calls, friction, sources
}

// kindTable is the kinds seen in at least one of the weeks, the highest rate in
// the latest week first.
func kindTable(weeks []kindWeek, names map[string]kindName) report.KindTable {
	var t report.KindTable
	seen := map[string]bool{}
	for _, w := range weeks {
		if w.word != "" {
			continue
		}
		t.Read = true
		for kind, n := range w.counts {
			if n > 0 {
				seen[kind] = true
			}
		}
	}

	var all []kindRow
	for kind := range seen {
		name, ok := names[kind]
		if !ok {
			name = kindName{coach.Printable(kind), unknownKind}
		}
		r := overWeeks(weeks, kind)
		r.name, r.key = name.name, kind
		r.cells.Kind, r.cells.Words = name.name, name.words
		all = append(all, r)
	}
	slices.SortFunc(all, mostFirst)
	for _, r := range all {
		t.Rows = append(t.Rows, r.cells)
	}
	return t
}

// kindRow is one kind in one project over the saved weeks. What the row is
// called, a kind or a project, is for the caller to fill in: name is how that is
// printed and key tells two apart that print the same.
type kindRow struct {
	name, key       string
	latest, highest float64 // rates, and -1 for none
	with, of        int     // the weeks that had the kind, and those that could be read for it
	cells           report.ProjectKind
}

// mostFirst orders rows by the rate of the latest week, then by the highest.
func mostFirst(a, b kindRow) int {
	return cmp.Or(cmp.Compare(b.latest, a.latest), cmp.Compare(b.highest, a.highest),
		strings.Compare(a.name, b.name), strings.Compare(a.key, b.key))
}

// overWeeks is the row of a kind in weeks, which are oldest first and at least
// one.
func overWeeks(weeks []kindWeek, kind string) kindRow {
	latest := weeks[len(weeks)-1]
	r := kindRow{latest: latest.rate(kind), highest: -1,
		cells: report.ProjectKind{Latest: latest.cell(kind), Before: "-", Highest: "-"}}
	if len(weeks) > 1 {
		last := weeks[len(weeks)-2]
		r.cells.Before = last.cell(kind)
		if _, gap := unsavedBetween(last.label, latest.label); gap {
			r.cells.Before = report.NoWeekSaved
		}
	}
	for i, w := range weeks {
		// One cell for each row of the history, which has these gaps too.
		if i > 0 {
			if _, gap := unsavedBetween(weeks[i-1].label, w.label); gap {
				r.cells.Rates = append(r.cells.Rates, report.NoWeekSaved)
			}
		}
		r.cells.Rates = append(r.cells.Rates, w.rateCell(kind))
		n := w.counts[kind]
		if w.word != "" || n < 0 {
			continue
		}
		r.of++
		if n > 0 {
			r.with++
		}
		// The newest of equal weeks, since they are oldest first.
		if rate := w.rate(kind); rate >= 0 && rate >= r.highest {
			r.highest, r.cells.Highest = rate, fmt.Sprintf("%.2f (%s)", rate, w.label)
		}
	}
	r.cells.Weeks = fmt.Sprintf("%d of %d", r.with, r.of)
	return r
}
