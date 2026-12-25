package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/store"
)

// cmdCoachShow is `coach show <id>`: the failed calls behind a saved proposal,
// read from the local transcripts. It writes nothing.
func cmdCoachShow(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach show", flag.ContinueOnError)
	proposals := fs.String("proposals", "", "proposals file (default the newest under ~/claude-weekly-insights/coach, or under coach/projects/<key> with --project)")
	projectFlag := fs.String("project", "", "show a proposal for DIR/CLAUDE.md, from coach --project DIR")
	var ids []string
	for {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() == 0 {
			break
		}
		ids = append(ids, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if err := checkProjectFlag(fs); err != nil {
		return err
	}
	if len(ids) != 1 {
		return errors.New("usage: weekly-insights coach show <id> [--project DIR] [--proposals FILE]")
	}
	paths, err := store.DefaultPaths()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	var res coach.Result
	if *projectFlag != "" {
		dir, err := projectDir(*projectFlag, resolveClaudeDir("", home))
		if err != nil {
			return err
		}
		res, _, err = coach.LoadProjectProposals(reports, dir, *proposals)
		if err != nil {
			// It can quote the file, which may hold anything.
			return errors.New(coach.Printable(err.Error()))
		}
	} else if res, _, err = coach.LoadProposals(reports, *proposals); err != nil {
		return err
	}
	ps, err := coach.Select(append(res.Proposals, res.Suppressed...), ids)
	if err != nil {
		msg := coach.Printable(err.Error())
		if *projectFlag == "" {
			msg += "; a project's proposal needs --project DIR"
		}
		return errors.New(msg)
	}
	shown, err := showProposal(paths, ps[0])
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, coach.ShowText(shown))
	return err
}

// showProposal finds the moments behind p in the sessions its evidence names.
// The window is not worked out again: a run without --end ends at the time it
// ran, and the proposals file keeps only the date.
func showProposal(paths store.Paths, p coach.Proposal) (coach.Shown, error) {
	s := coach.Shown{Proposal: p}
	// A proposals file is plain JSON on disk, so it is checked as apply does.
	if err := coach.Validate(p); err != nil {
		return s, fmt.Errorf("refusing an invalid proposal: %w", err)
	}
	match, err := coach.MomentMatch(p)
	if err != nil {
		return s, err
	}
	// A file that names a session twice would show its moments twice.
	p.Evidence.SessionIDs = slices.Compact(slices.Sorted(slices.Values(p.Evidence.SessionIDs)))
	s.Proposal = p
	for _, session := range p.Evidence.SessionIDs {
		if !store.ValidSessionID(session) {
			return s, fmt.Errorf("refusing an invalid proposal: %q is not a session ID", session)
		}
		ids, files := failures.Transcripts(paths, session)
		read := 0
		for i, id := range ids {
			ms, err := failures.Moments(files[i], id, match)
			if err != nil {
				continue
			}
			read++
			s.Moments = append(s.Moments, ms...)
		}
		if read == 0 {
			s.Lost = append(s.Lost, session)
		}
		if read > 1 {
			s.Shared = append(s.Shared, session)
		}
	}
	return s, nil
}
