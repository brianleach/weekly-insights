package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// cmdCoachAccept is `coach accept <id>`, a dry run unless --write is given. It
// writes a line to applied.jsonl and never the CLAUDE.md it reads.
func cmdCoachAccept(w io.Writer, args []string) error {
	fs := flag.NewFlagSet("coach accept", flag.ContinueOnError)
	write := fs.Bool("write", false, "record the words; without it nothing is written")
	claudeDir := fs.String("claude-dir", "", "Claude config directory (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	projectFlag := fs.String("project", "", "accept an edit of a fix in DIR/CLAUDE.md (writes only the reports directory)")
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
		return errors.New("usage: weekly-insights coach accept <id> [--project DIR] [--claude-dir DIR] [--write]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	opt := coach.Options{
		ClaudeDir:  resolveClaudeDir(*claudeDir, home),
		ReportsDir: filepath.Join(home, "claude-weekly-insights"),
		Write:      *write,
	}
	if *projectFlag != "" {
		if opt.Project, err = projectDir(*projectFlag, opt.ClaudeDir); err != nil {
			return err
		}
	}
	a, err := coach.Accept(ids[0], opt)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "%s  %s\n", a.ID, a.Path)
	fmt.Fprintf(w, "words on record:\n%s\n", strings.TrimRight(a.Was, "\n"))
	fmt.Fprintf(w, "taken as the fix now, from its comment to the next blank line, coach comment or heading:\n%s\n", strings.TrimRight(a.Block, "\n"))
	fmt.Fprintln(w, "when the edit was made is not known, so only weeks that start after accepting count for the new words")
	if *write {
		fmt.Fprintln(w, "accepted: recorded in applied.jsonl; CLAUDE.md was not changed")
	} else {
		fmt.Fprintln(w, "dry run: nothing was written; add --write to accept")
	}
	return nil
}
