package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
)

// outcomesWorstFirst is the order the project-check reason counts them in.
var outcomesWorstFirst = []string{coach.OutcomeRegressed, coach.OutcomeRemoved, coach.OutcomeUnmeasurable,
	coach.OutcomeNotYet, coach.OutcomeHolding, coach.OutcomeStuck}

// weekProjectCheck is `coach check --project` for every project with a fix
// still applied. It returns one section per project, a one-line reason, and
// the first project's error; an error in one project never stops the rest. A
// project whose directory is gone is not judged and gets no verdict line: an
// unmounted disk is not a removed fix, and a removed verdict counts against
// the kind of fix from then on.
func weekProjectCheck(p store.Paths, cfg store.Config, reports string, now time.Time) ([]coach.ProjectSection, string, error) {
	dirs, err := coach.AppliedProjects(reports)
	if err != nil {
		return nil, "listing applied project fixes", err
	}
	if len(dirs) == 0 {
		return nil, "skipped: no applied project fixes", nil
	}
	var sections []coach.ProjectSection
	var firstErr error
	checked, gone, fixes := 0, 0, 0
	outcomes := map[string]int{}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
			gone++
			sections = append(sections, coach.ProjectSection{Dir: dir, NotJudged: "directory not found, not judged"})
			continue
		}
		vs, err := runCoachCheckProject(p, cfg, reports, dir, now)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", dir, err)
			}
			sections = append(sections, coach.ProjectSection{Dir: dir, NotJudged: "check failed: " + err.Error()})
			continue
		}
		checked++
		fixes += len(vs)
		for _, v := range vs {
			outcomes[v.Outcome]++
		}
		sections = append(sections, coach.ProjectSection{Dir: dir, Verdicts: vs})
	}
	notFound := ""
	if gone > 0 {
		notFound = "; " + plural(gone, "directory", "directories") + " not found"
	}
	if firstErr != nil {
		return sections, fmt.Sprintf("%d of %d projects checked%s", checked, len(dirs), notFound), firstErr
	}
	if fixes == 0 {
		return sections, "no fixes judged" + notFound, nil
	}
	var counts []string
	for _, o := range outcomesWorstFirst {
		if n := outcomes[o]; n > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n, o))
		}
	}
	return sections, fmt.Sprintf("%s in %s: %s%s", plural(fixes, "fix", "fixes"),
		plural(checked, "project", "projects"), strings.Join(counts, ", "), notFound), nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		many = one
	}
	return fmt.Sprintf("%d %s", n, many)
}
