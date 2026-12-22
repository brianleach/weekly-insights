package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// cmdCoachHistory is `coach history`: the track record of every applied fix
// and every kind of fix, read from coach/applied.jsonl, coach/checks.jsonl
// and the proposals files. With --project it reads that project's lines and
// files instead. It writes nothing anywhere.
func cmdCoachHistory(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach history", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the history as JSON")
	projectFlag := fs.String("project", "", "show the fixes applied to DIR/CLAUDE.md instead of the global ones")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	var project string
	var h coach.History
	if *projectFlag != "" {
		if project, err = projectDir(*projectFlag, resolveClaudeDir("", home)); err != nil {
			return err
		}
		h, err = loadProjectHistory(reports, project)
	} else {
		h, err = loadHistory(reports)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := marshalIndent(h)
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	text := coach.HistoryText(h)
	if project != "" {
		text = "project " + project + "\n" + text
		if len(h.Fixes) == 0 {
			text = "no applied fixes for project " + project + "\n"
		}
	}
	_, err = io.WriteString(w, text)
	return err
}

// loadHistory reads the three coach files under reports and builds the
// history. Records written before apply kept the change text get it from the
// proposals files, as coach check does.
func loadHistory(reports string) (coach.History, error) {
	recs, err := coach.Records(reports)
	if err != nil {
		return coach.History{}, err
	}
	fillChanges(reports, recs)
	vs, err := coach.AllVerdicts(reports)
	if err != nil {
		return coach.History{}, err
	}
	proposed, err := coach.ProposedWeeks(reports)
	if err != nil {
		return coach.History{}, err
	}
	return coach.BuildHistory(recs, vs, proposed), nil
}

// loadProjectHistory is loadHistory for one project's fixes, from that
// project's records, verdicts and proposals files only.
func loadProjectHistory(reports, project string) (coach.History, error) {
	recs, err := coach.ProjectRecords(reports, project)
	if err != nil {
		return coach.History{}, err
	}
	vs, err := coach.AllProjectVerdicts(reports, project)
	if err != nil {
		return coach.History{}, err
	}
	proposed, err := coach.ProjectProposedWeeks(reports, project)
	if err != nil {
		return coach.History{}, err
	}
	return coach.BuildHistory(recs, vs, proposed), nil
}
