package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/model"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
	"github.com/brianleach/weekly-insights/internal/transcript"
)

// cmdCoachShow is `coach show <id>`: the failed calls, corrections or sessions
// behind a saved proposal, read from the local transcripts and facets, or with
// --after those since a fix was applied. It writes nothing.
func cmdCoachShow(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach show", flag.ContinueOnError)
	proposals := fs.String("proposals", "", "proposals file (default the newest under ~/claude-weekly-insights/coach, or under coach/projects/<key> with --project)")
	projectFlag := fs.String("project", "", "show a proposal for DIR/CLAUDE.md, from coach --project DIR")
	after := fs.Bool("after", false, "show what still happened since the fix was applied, per window of coach check")
	var cf commonFlags
	fs.StringVar(&cf.root, "root", "", "override the usage-data directory (for testing), as given to coach")
	fs.StringVar(&cf.config, "config", "", "with --after: path to a JSON config file, as given to coach check")
	claudeDir := fs.String("claude-dir", "", "Claude config directory, as given to coach check (default $CLAUDE_CONFIG_DIR or ~/.claude)")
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
		return errors.New("usage: weekly-insights coach show <id> [--project DIR] [--proposals FILE] [--root DIR], or coach show --after <id> [--project DIR] [--config FILE] [--root DIR] [--claude-dir DIR]")
	}
	if *after && *proposals != "" {
		return errors.New("--after does not take --proposals: it reads the record of the applied fix")
	}
	if !*after && cf.config != "" {
		return errors.New("--config needs --after: a proposal names its own sessions")
	}
	paths, o, err := cf.resolve()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	reports := filepath.Join(home, "claude-weekly-insights")
	cd, dir := resolveClaudeDir(*claudeDir, home), ""
	if *projectFlag != "" {
		if dir, err = projectDir(*projectFlag, cd); err != nil {
			return err
		}
	}
	if *after {
		a, err := showAfter(paths, o.Config, reports, cd, dir, ids[0], time.Now().UTC())
		if err != nil {
			return errors.New(coach.Printable(err.Error()))
		}
		_, err = io.WriteString(w, coach.AfterText(a))
		return err
	}
	var res coach.Result
	if dir != "" {
		res, _, err = coach.LoadProjectProposals(reports, dir, *proposals)
		if err != nil {
			// It can quote the file, which may hold anything.
			return errors.New(coach.Printable(err.Error()))
		}
	} else if res, _, err = coach.LoadProposals(reports, *proposals); err != nil {
		return errors.New(coach.Printable(err.Error()))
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

// showProposal finds what p rests on in the sessions its evidence names. The
// window is not worked out again: a run without --end ends at the time it ran,
// and the proposals file keeps only the date.
func showProposal(paths store.Paths, p coach.Proposal) (coach.Shown, error) {
	s := coach.Shown{Proposal: p}
	// A proposals file is plain JSON on disk, so it is checked as apply does.
	if err := coach.Validate(p); err != nil {
		return s, fmt.Errorf("refusing an invalid proposal: %w", err)
	}
	label, err := coach.FrictionLabel(p)
	if err != nil {
		return s, err
	}
	bySession := label != "" || p.Rule == coach.RuleCorrection
	var match func(failures.Failure) bool
	if !bySession {
		if match, err = coach.MomentMatch(p); err != nil {
			return s, err
		}
	}
	if len(p.Evidence.SessionIDs) == 0 {
		return s, coach.NoSessions(p)
	}
	// A file that names a session twice would show its moments twice.
	p.Evidence.SessionIDs = slices.Compact(slices.Sorted(slices.Values(p.Evidence.SessionIDs)))
	s.Proposal = p
	for _, session := range p.Evidence.SessionIDs {
		if !store.ValidSessionID(session) {
			return s, fmt.Errorf("refusing an invalid proposal: %q is not a session ID", session)
		}
	}
	if bySession {
		err = showSessions(paths, &s, label)
		return s, err
	}
	for _, session := range p.Evidence.SessionIDs {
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

// showSessions fills s for a proposal that counts sessions. A session with no
// transcript left is still listed for a friction label, from the caches.
func showSessions(paths store.Paths, s *coach.Shown, label string) error {
	all, err := paths.LoadAllMeta()
	if err != nil {
		return err
	}
	metas := map[string]model.SessionMeta{}
	for _, m := range all {
		metas[m.SessionID] = m
	}
	for _, session := range s.Proposal.Evidence.SessionIDs {
		ids, files := failures.Transcripts(paths, session)
		transcripts := map[string]string{}
		for i, id := range ids {
			transcripts[id] = files[i]
		}
		if label != "" {
			ids = append(ids, cachedIDs(paths, metas, session)...)
		}
		var found, counted []coach.ShownSession
		for _, id := range slices.Compact(slices.Sorted(slices.Values(ids))) {
			x := showSession(paths, s.Proposal, id, transcripts[id], metas[id], label)
			if label == "" && !x.Read {
				continue
			}
			found = append(found, x)
			if x.Label > 0 || (label == "" && len(x.Turns) > 0) {
				counted = append(counted, x)
			}
		}
		// Of several sessions with one short ID, those that fit are meant.
		if len(counted) > 0 {
			found = counted
		}
		if !slices.ContainsFunc(found, func(x coach.ShownSession) bool { return x.Read }) {
			s.Lost = append(s.Lost, session)
		}
		if len(found) > 1 {
			s.Shared = append(s.Shared, session)
		}
		s.Sessions = append(s.Sessions, found...)
	}
	return nil
}

// cachedIDs is the full IDs the caches hold for a short one.
func cachedIDs(paths store.Paths, metas map[string]model.SessionMeta, session string) []string {
	var out []string
	for id := range metas {
		out = append(out, id)
	}
	for _, dir := range []string{paths.WeeklyFacets(), paths.BuiltinFacets()} {
		names, _ := filepath.Glob(filepath.Join(dir, session+"*.json"))
		for _, n := range names {
			out = append(out, strings.TrimSuffix(filepath.Base(n), ".json"))
		}
	}
	return slices.DeleteFunc(out, func(id string) bool {
		return snapshot.ShortID(id) != session || !store.ValidSessionID(id)
	})
}

// showSession reads one session. path is empty when it has no transcript, and
// m when the metadata cache has no record of it.
func showSession(paths store.Paths, p coach.Proposal, id, path string, m model.SessionMeta, label string) coach.ShownSession {
	x := coach.ShownSession{ID: id}
	facets, _ := paths.LoadFacets(id)
	if facets != nil {
		x.Facets, x.Detail = true, strings.TrimSpace(facets.FrictionDetail)
		x.Label = snapshot.FrictionCount(facets, label)
	}
	turns, err := failures.Turns(path)
	x.Read = err == nil
	if m.SessionID == "" {
		m, _ = transcript.Summarize(path)
	}
	x.Start, x.Project = m.StartTime, m.ProjectPath
	x.Open(turns, coach.QuotesOf(p, facets))
	return x
}
