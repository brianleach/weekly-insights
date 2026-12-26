package main

import (
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// A revert that starts between the two reads of a check waits until both are
// done, so the check does not say that the person took the fix out.
func TestCheckReadsRecordsAndFilesTogether(t *testing.T) {
	for _, scope := range []string{"global", "project"} {
		t.Run(scope, func(t *testing.T) {
			h := newProjectHome(t)
			h.standard()
			opt := h.options(projectApplied)
			load := func() ([]coach.Record, error) { return coach.ProjectRecords(h.reports(), h.project) }
			read := targetFiles
			args := []string{"--project", h.project}
			if scope == "global" {
				opt.Project, args = "", nil
				load = func() ([]coach.Record, error) { return coach.Records(h.reports()) }
				read = globalFiles(h.claude)
			}
			ps := byRule(h.coach(args...), coach.RuleHarness)[:1]
			if _, err := coach.Apply(ps, opt); err != nil {
				t.Fatal(err)
			}
			reverted := make(chan error, 1)
			_, active, files, err := readSettled(h.reports(), func() ([]coach.Record, error) {
				recs, err := load()
				go func() {
					_, err := coach.Revert(ps[0].ID, opt)
					reverted <- err
				}()
				time.Sleep(100 * time.Millisecond)
				return recs, err
			}, coach.Active, read)
			if err != nil || len(active) != 1 || !strings.Contains(files(active[0]).ClaudeMD, ps[0].Change) {
				t.Errorf("%d fixes on record, %v, and not in the file that was read", len(active), err)
			}
			if err := <-reverted; err != nil {
				t.Errorf("the revert after it: %v", err)
			}
		})
	}
}
