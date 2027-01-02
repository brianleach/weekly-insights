package main

import (
	"flag"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/window"
)

const (
	weekDays   = 7
	noSessions = "no sessions"
	notSaved   = "not saved"
	labelDate  = "2006-01-02"
)

// reportProjectFlags refuses report --project with an empty value, and with a
// flag that picks weeks or writes files: the history is every saved week, and
// it is printed. It refuses --kinds without a project and as a page.
func reportProjectFlags(fs *flag.FlagSet) error {
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	var project, kinds, asHTML bool
	var other string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "project":
			project = true
		case "kinds":
			kinds = f.Value.String() == "true"
		case "html":
			asHTML = f.Value.String() == "true"
		case "trend", "current", "previous", "out":
			if other == "" {
				other = f.Name
			}
		}
	})
	if project && other != "" {
		return fmt.Errorf("--project shows one project over every saved week and cannot be used with --%s", other)
	}
	if kinds && !project {
		return fmt.Errorf("--kinds says what goes wrong in one project and needs --project DIR")
	}
	if kinds && asHTML {
		return fmt.Errorf("--kinds cannot be used with --html: the page comes from report --project DIR --html, without --kinds")
	}
	return nil
}

// reportProject is report --project: one project over every saved week of 7
// days, oldest first. It reads snaps and nothing else: no transcript, no
// metadata and nothing in dir, which need not exist any more. With kinds it is
// what goes wrong in the project instead of the totals.
func reportProject(snaps []snapshot.Snapshot, dir, snapshotsDir string, asHTML, kinds bool) error {
	h, weeks, found := projectHistory(snaps, dir)
	if weeks == 0 {
		return errNoWeeks(snapshotsDir, h.LeftOut)
	}
	if !found {
		return fmt.Errorf("no saved week has a session under %s: \"weekly-insights report\" lists the projects of the newest week", coach.Printable(dir))
	}
	if kinds {
		fmt.Print(report.Kinds(projectKinds(snaps, dir, h)))
		return nil
	}
	if asHTML {
		fmt.Print(report.ProjectWeeksHTML(h))
		return nil
	}
	fmt.Print(report.ProjectWeeks(h))
	return nil
}

func errNoWeeks(snapshotsDir string, leftOut int) error {
	return fmt.Errorf("no saved week of %d days in %s (%d saved of another length): run \"weekly-insights aggregate --days %d\" first",
		weekDays, snapshotsDir, leftOut, weekDays)
}

// projectWeeks are the saved weeks of 7 days in snaps, oldest first, and which
// recorded paths are at or under dir.
func projectWeeks(snaps []snapshot.Snapshot, dir string) (weeks []snapshot.Snapshot, under func(path string) bool) {
	// A session records its directory resolved or not, so dir counts in both
	// forms. Each recorded path is asked once, so none is counted twice.
	dirs := spellings(dir)
	return sevenDays(snaps), func(path string) bool {
		return slices.ContainsFunc(dirs, func(d string) bool { return window.Under(path, d) })
	}
}

// sevenDays are the saved weeks of 7 days in snaps, in their order.
func sevenDays(snaps []snapshot.Snapshot) []snapshot.Snapshot {
	var weeks []snapshot.Snapshot
	for _, s := range snaps {
		// A length of 0 or less is 7 days, as in snapshot.FileName.
		if s.Window.Days <= 0 || s.Window.Days == weekDays {
			weeks = append(weeks, s)
		}
	}
	return weeks
}

// projectHistory is dir over every saved week of 7 days in snaps, oldest
// first, how many such weeks there are, and whether any has a session under
// dir.
func projectHistory(snaps []snapshot.Snapshot, dir string) (h report.ProjectHistory, saved int, found bool) {
	weeks, under := projectWeeks(snaps, dir)
	h = report.ProjectHistory{Project: coach.Printable(dir), LeftOut: len(snaps) - len(weeks)}
	for i, s := range weeks {
		if i > 0 {
			if gap, ok := unsavedBetween(weeks[i-1].Window.Label, s.Window.Label); ok {
				h.Weeks = append(h.Weeks, gap)
			}
		}
		row, sessions := projectWeek(s, under)
		found = found || sessions > 0
		h.Weeks = append(h.Weeks, row)
	}
	return h, len(weeks), found
}

// projectWeek is the row of one saved week, and the sessions it holds for the
// project. Where something was not counted the cell says why in a word, and is
// never a 0.
func projectWeek(s snapshot.Snapshot, under func(path string) bool) (report.ProjectWeek, int) {
	row := func(sessions int, read, failed, avoidable, rate string) (report.ProjectWeek, int) {
		return report.ProjectWeek{Week: s.Window.Label, Sessions: strconv.Itoa(sessions),
			Read: read, Failed: failed, Avoidable: avoidable, Rate: rate}, sessions
	}
	// A nil by_project is a week of a version that did not save the numbers. An
	// empty one is a week without sessions.
	if s.ByProject == nil {
		n := 0
		for path, sessions := range s.Projects {
			if under(path) {
				n += sessions
			}
		}
		if n > 0 {
			return row(n, notSaved, notSaved, notSaved, notSaved)
		}
		return row(0, noSessions, noSessions, noSessions, noSessions)
	}
	c := addUp(s.ByProject, under)
	switch {
	case c.Sessions == 0:
		return row(0, noSessions, noSessions, noSessions, noSessions)
	case c.TranscriptsRead == 0:
		return row(c.Sessions, fmt.Sprintf("none of %d", c.Sessions), notKnown, notKnown, notKnown)
	}
	return row(c.Sessions, fmt.Sprintf("%d of %d", c.TranscriptsRead, c.Sessions),
		strconv.Itoa(c.Failed), strconv.Itoa(c.Avoidable), avoidableRate(c))
}

// unsavedBetween is the row for the weeks nobody saved between two neighbours,
// when their labels are dates 14 days apart or more. It is one row however long
// the stretch is, so a damaged date cannot make thousands. A file that could
// not be read is such a stretch too, since it is not among the saved weeks.
func unsavedBetween(before, after string) (report.ProjectWeek, bool) {
	a, errA := time.Parse(labelDate, before)
	b, errB := time.Parse(labelDate, after)
	if errA != nil || errB != nil || b.Sub(a) < 2*weekDays*24*time.Hour {
		return report.ProjectWeek{}, false
	}
	// The week labelled after is its label and the six days before it.
	first, last := a.AddDate(0, 0, 1), b.AddDate(0, 0, -weekDays)
	const w = report.NoWeekSaved
	return report.ProjectWeek{Week: first.Format(labelDate) + " to " + last.Format(labelDate),
		Sessions: w, Read: w, Failed: w, Avoidable: w, Rate: w}, true
}
