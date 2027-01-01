package report

import (
	"fmt"
	"strings"
)

// ProjectKind is one kind of thing that went wrong in a project, each cell as it
// is printed.
type ProjectKind struct {
	Kind, Words, Latest, Before, Highest, Weeks string
}

// KindTable is the kinds of one sort, in the order they are printed. Read says
// whether any week could be read for it.
type KindTable struct {
	Rows []ProjectKind
	Read bool
}

// ProjectKinds is what went wrong in the project of a history. Latest and
// Before are the labels of the newest saved week and of the saved week before
// it, which is empty when there is none.
type ProjectKinds struct {
	ProjectHistory
	Latest, Before  string
	Calls, Friction KindTable
	// MixedSources says that the facets of the weeks are from more than one
	// source.
	MixedSources bool
	Coach        string // the command that proposes fixes
}

const (
	kindsHead = "| Kind | What Claude did | Latest | Week before | Highest | Weeks with it |\n|---|---|---:|---:|---:|---:|"

	mixedSourcesNote = "The facets of these weeks are from more than one source, and two sources do not label friction alike, " +
		"so a difference between weeks may come from that."
	kindsNote = "1.50 (6 in 4) is 6 in 4 sessions, 1.50 per session. Calls are counted in the sessions whose transcript was read, " +
		"friction in those with facets, and a rate needs 3 of them. Weeks that overlap share sessions, so nothing is added up over weeks."
)

func (k ProjectKinds) weeksLine() string {
	s := fmt.Sprintf("%s. The latest is %s", plural(k.saved(), "saved week"), k.Latest)
	if k.Before != "" {
		s += ", the saved week before it " + k.Before
	}
	return s + "."
}

// Kinds renders what went wrong in a project as text.
func Kinds(k ProjectKinds) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	table := func(t KindTable) {
		line("")
		switch {
		case !t.Read:
			line("No week could be read.")
		case len(t.Rows) == 0:
			line("None in the weeks that could be read.")
		default:
			line(kindsHead)
			for _, r := range t.Rows {
				line("| " + strings.Join(escapePipes([]string{r.Kind, r.Words, r.Latest, r.Before, r.Highest, r.Weeks}), " | ") + " |")
			}
		}
		line("")
	}
	line("# What goes wrong: " + k.Project)
	line("")
	line(k.weeksLine())
	if k.LeftOut > 0 {
		line(k.leftOut())
	}
	line("")
	line("## Avoidable failed calls")
	table(k.Calls)
	line("## Friction")
	table(k.Friction)
	if k.MixedSources && len(k.Friction.Rows) > 0 {
		line("_" + mixedSourcesNote + "_")
		line("")
	}
	line("_" + kindsNote + "_")
	line("")
	line("For proposed fixes, from the sessions still on disk: " + k.Coach)
	return b.String()
}
