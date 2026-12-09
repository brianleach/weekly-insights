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
// and the proposals files. It writes nothing anywhere.
func cmdCoachHistory(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach history", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the history as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	h, err := loadHistory(filepath.Join(home, "claude-weekly-insights"))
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
	_, err = io.WriteString(w, coach.HistoryText(h))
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
