package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/window"
)

// cmdCoachCheck is `coach check`: every applied fix not reverted, judged
// against the snapshots saved after it. It reads the Claude config directory
// and appends the verdicts to coach/checks.jsonl.
func cmdCoachCheck(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach check", flag.ContinueOnError)
	var cf commonFlags
	fs.StringVar(&cf.config, "config", "", "path to a JSON config file")
	fs.StringVar(&cf.root, "root", "", "override the usage-data directory (for testing)")
	asJSON := fs.Bool("json", false, "print the verdicts as JSON")
	claudeDir := fs.String("claude-dir", "", "Claude config directory to read CLAUDE.md and settings.json from (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, o, err := cf.resolve()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	vs, err := runCoachCheck(p, o.Config, reports, resolveClaudeDir(*claudeDir, home), time.Now().UTC())
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := marshalIndent(vs)
		if err != nil {
			return err
		}
		_, err = w.Write(append(b, '\n'))
		return err
	}
	_, err = io.WriteString(w, coach.CheckText(vs))
	return err
}

// runCoachCheck judges every active applied record and appends the verdicts.
func runCoachCheck(p store.Paths, cfg store.Config, reports, claudeDir string, now time.Time) ([]coach.Verdict, error) {
	recs, err := coach.Records(reports)
	if err != nil {
		return nil, err
	}
	active := coach.Active(recs)
	if len(active) == 0 {
		return nil, nil
	}
	fillChanges(reports, active)
	snaps, err := snapshot.List(p)
	if err != nil {
		return nil, err
	}
	files, _, err := readClaudeFiles(claudeDir)
	if err != nil {
		return nil, err
	}
	cache := map[string][]failures.Failure{}
	fails := func(s snapshot.Snapshot) []failures.Failure {
		key := fmt.Sprintf("%s/%d", s.Window.Label, s.Window.Days)
		if fs, ok := cache[key]; ok {
			return fs
		}
		end, err := time.Parse(time.RFC3339, s.Window.End)
		if err != nil {
			d, _ := time.Parse("2006-01-02", s.Window.Label)
			end = d.Add(24*time.Hour - time.Second)
		}
		var fs []failures.Failure
		if r, err := window.Select(p, window.Options{Days: s.Window.Days, End: end, Config: cfg}); err == nil {
			fs = failures.Collect(p, r.Substantive)
		}
		cache[key] = fs
		return fs
	}
	vs := make([]coach.Verdict, 0, len(active))
	for _, rec := range active {
		v := coach.Check(rec, snaps, fails, files)
		v.CheckedAt = now
		vs = append(vs, v)
	}
	return vs, coach.AppendChecks(reports, vs)
}

// fillChanges completes records written before apply kept the change text,
// from the proposals files that still name their IDs.
func fillChanges(reports string, recs []coach.Record) {
	names, _ := filepath.Glob(filepath.Join(reports, "coach", "proposals-*.json"))
	for i := range recs {
		for _, n := range names {
			if recs[i].Change != "" {
				break
			}
			res, _, err := coach.LoadProposals(reports, n)
			if err != nil {
				continue
			}
			for _, pr := range res.Proposals {
				if pr.ID == recs[i].ID {
					recs[i].Title, recs[i].Change = pr.Title, pr.Change
					if recs[i].Days == 0 {
						recs[i].Days = coach.DaysOf(n)
					}
				}
			}
		}
	}
}
