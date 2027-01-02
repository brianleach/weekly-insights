package report

import "strings"

// KindProject is one project that had a kind, each cell as it is printed.
type KindProject struct {
	Project, Latest, Before, Highest, Weeks string
}

// KindProjects is one kind of thing that went wrong, in every project that had
// it, in the order they are printed.
type KindProjects struct {
	Kind, Words string // Words is empty for a kind this version does not know
	Friction    bool   // else an avoidable failed call
	// Weeks is how many saved weeks there are, LeftOut how many windows of another
	// length. Latest and Before are as in ProjectKinds.
	Weeks, LeftOut int
	Latest, Before string
	Rows           []KindProject
	// None and Unread are the projects without a row: those that had none in the
	// weeks that could be read, and those without such a week.
	None, Unread int
	Read         bool // whether any week could be read for it
	MixedSources bool
	Next         string // the command that shows every kind of the first project
}

// what says in words what the kind is.
func (k KindProjects) what() string {
	s := "Another version of this tool saved this name, and this one does not know it."
	if k.Words != "" {
		s = "Claude " + k.Words + "."
	}
	if k.Friction {
		return s + " It is friction."
	}
	return s + " It is an avoidable failed call."
}

// notListed counts the projects without a row, and is empty when there is none.
func (k KindProjects) notListed() string {
	var parts []string
	if k.None > 0 {
		parts = append(parts, plural(k.None, "project")+" had none in the weeks that could be read")
	}
	if k.Unread > 0 {
		parts = append(parts, plural(k.Unread, "project")+" had no week that could be read for it")
	}
	if len(parts) == 0 {
		return ""
	}
	return "Not listed: " + strings.Join(parts, ", and ") + "."
}

// KindByProject renders where one kind happens as text.
func KindByProject(k KindProjects) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s); b.WriteByte('\n') }
	line("# Where it goes wrong: " + k.Kind)
	line("")
	line(k.what())
	line(weeksLine(k.Weeks, k.Latest, k.Before))
	if k.LeftOut > 0 {
		line(ProjectHistory{LeftOut: k.LeftOut}.leftOut())
	}
	line("")
	if len(k.Rows) == 0 {
		line(KindTable{Read: k.Read}.empty())
	} else {
		line("| Project | Latest | Week before | Highest | Weeks with it |")
		line("|---|---:|---:|---:|---:|")
		for _, r := range k.Rows {
			line("| " + strings.Join(escapePipes([]string{r.Project, r.Latest, r.Before, r.Highest, r.Weeks}), " | ") + " |")
		}
	}
	line("")
	if s := k.notListed(); s != "" {
		line(s)
		line("")
	}
	if k.MixedSources {
		line("_" + twoSources + "so a difference between weeks or projects may come from that._")
		line("")
	}
	line("_" + kindsNote + "_")
	if k.Next != "" {
		line("")
		line("For every kind in the first of them: " + k.Next)
	}
	return b.String()
}
