package main

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/report"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/window"
)

// reportKindFlags refuses report --kind without a name, and with a flag that
// picks a project or weeks or makes a page: it is one kind in every project over
// every saved week, and it is printed.
func reportKindFlags(fs *flag.FlagSet) error {
	var given, empty bool
	var other string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "kind":
			given, empty = true, f.Value.String() == ""
		case "project", "kinds", "html", "trend", "current", "previous", "out":
			if f.Value.String() != "false" && other == "" {
				other = f.Name
			}
		}
	})
	switch {
	case !given:
		return nil
	case empty:
		return errors.New("--kind needs a name; it takes one of these:\n" + kindList())
	case other == "project" || other == "kinds":
		return fmt.Errorf("--kind shows one kind in every project and cannot be used with --%s: report --project DIR --kinds has every kind of one project", other)
	case other != "":
		return fmt.Errorf("--kind shows one kind over every saved week, as text, and cannot be used with --%s", other)
	}
	return nil
}

// kindList is the names this version counts, as the errors of --kind list them.
func kindList() string {
	calls, friction := kindNames()
	names := func(kinds map[string]kindName) string {
		var out []string
		for _, k := range kinds {
			out = append(out, k.name)
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	return "avoidable failed calls: " + names(calls) + "\nfriction: " + names(friction)
}

// savedKind is a kind as the saved weeks name it. Its words are empty when this
// version does not know it.
type savedKind struct {
	key, words string
	friction   bool
}

// findKind is the kind that report --kinds prints as name: one this version
// counts, or one that only a saved week has.
func findKind(name string, weeks []snapshot.Snapshot) (savedKind, error) {
	calls, friction := kindNames()
	tables := []struct {
		names map[string]kindName
		saved func(snapshot.ProjectCounts) map[string]int
	}{
		{calls, func(c snapshot.ProjectCounts) map[string]int { return c.Known }},
		{friction, func(c snapshot.ProjectCounts) map[string]int { return c.Friction }},
	}
	for i, t := range tables {
		for key, k := range t.names {
			if k.name == name {
				return savedKind{key, k.words, i == 1}, nil
			}
		}
	}
	for i, t := range tables {
		var keys []string
		for _, s := range weeks {
			for _, c := range s.ByProject {
				for key, n := range t.saved(c) {
					if _, known := t.names[key]; !known && n > 0 && coach.Printable(key) == name {
						keys = append(keys, key)
					}
				}
			}
		}
		if len(keys) > 0 {
			// Two names can print the same, and then it is the same one every time.
			return savedKind{key: slices.Min(keys), friction: i == 1}, nil
		}
	}
	return savedKind{}, fmt.Errorf("no saved week and no rule has a kind %q; --kind takes one of these:\n%s", name, kindList())
}

// reportKind is report --kind: one kind in every project that had it, over every
// saved week of 7 days. It reads snaps and no session, and opens no file in a
// project: window.Projects looks for a .git entry to group the recorded paths.
func reportKind(snaps []snapshot.Snapshot, name, snapshotsDir, home, claudeDir string) error {
	weeks := sevenDays(snaps)
	if len(weeks) == 0 {
		return errNoWeeks(snapshotsDir, len(snaps))
	}
	kind, err := findKind(name, weeks)
	if err != nil {
		return err
	}
	fmt.Print(report.KindByProject(kindProjects(weeks, kind, home, claudeDir, report.KindProjects{
		Kind: name, Words: kind.words, Friction: kind.friction, LeftOut: len(snaps) - len(weeks)})))
	return nil
}

// kindProjects fills in k from weeks, which are oldest first and at least one.
func kindProjects(weeks []snapshot.Snapshot, kind savedKind, home, claudeDir string, k report.KindProjects) report.KindProjects {
	k.Weeks, k.Latest = len(weeks), weeks[len(weeks)-1].Window.Label
	if len(weeks) > 1 {
		k.Before = weeks[len(weeks)-2].Window.Label
	}

	sources := map[string]bool{}
	var rows []kindRow
	var none *kindRow
	dirs, belongs := projectsOf(weeks, home, claudeDir)
	for _, dir := range append(dirs, noProject) {
		calls, friction, from := kindWeeks(weeks, func(path string) bool { return belongs[path] == dir })
		if kind.friction {
			calls = friction
		}
		r := overWeeks(calls, kind.key)
		r.name, r.key = coach.Printable(dir), dir
		k.Read = k.Read || r.of > 0
		switch {
		case r.with > 0:
			maps.Copy(sources, from)
			if dir == noProject {
				none = &r
			} else {
				rows = append(rows, r)
			}
		case dir == noProject:
		case r.of > 0:
			k.None++
		default:
			k.Unread++
		}
	}
	slices.SortFunc(rows, mostFirst)
	if len(rows) > 0 {
		k.Next = "weekly-insights report --project " + coach.ShellQuote(rows[0].key) + " --kinds"
	}
	if none != nil {
		rows = append(rows, *none)
	}
	for _, r := range rows {
		k.Rows = append(k.Rows, report.KindProject{Project: r.name, Latest: r.cells.Latest,
			Before: r.cells.Before, Highest: r.cells.Highest, Weeks: r.cells.Weeks})
	}
	k.MixedSources = kind.friction && len(sources) > 1
	return k
}

// projectsOf is the projects of all weeks together, so that one repository is
// one of them in every week, and for each recorded path the one it belongs to,
// or noProject.
func projectsOf(weeks []snapshot.Snapshot, home, claudeDir string) (dirs []string, belongs map[string]string) {
	belongs = map[string]string{}
	for _, s := range weeks {
		for path := range s.ByProject {
			belongs[path] = noProject
		}
		if s.ByProject == nil {
			for path := range s.Projects {
				belongs[path] = noProject
			}
		}
	}
	dirs, _ = window.Projects(slices.Collect(maps.Keys(belongs)), spellings(home), spellings(claudeDir))
	for path := range belongs {
		if i := slices.IndexFunc(dirs, func(dir string) bool { return window.Under(path, dir) }); i >= 0 {
			belongs[path] = dirs[i]
		}
	}
	return dirs, belongs
}
