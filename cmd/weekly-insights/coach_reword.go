package main

import (
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// cmdCoachReword is `coach reword <id>`, a dry run unless --write is given.
func cmdCoachReword(w io.Writer, stdin io.Reader, args []string) error {
	fs := flag.NewFlagSet("coach reword", flag.ContinueOnError)
	text := fs.String("text", "", "the new words: 1 to 3 lines that each start with \"- \"")
	from := fs.String("file", "", "read the new words from this file (- for standard input)")
	write := fs.Bool("write", false, "change the file; without it nothing is written")
	claudeDir := fs.String("claude-dir", "", "Claude config directory (default $CLAUDE_CONFIG_DIR or ~/.claude)")
	projectFlag := fs.String("project", "", "reword a fix applied to DIR/CLAUDE.md (writes only DIR/CLAUDE.md and the reports directory)")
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
	sources := 0
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "text" || f.Name == "file" {
			sources++
		}
	})
	if len(ids) != 1 || sources != 1 {
		return errors.New("usage: weekly-insights coach reword <id> (--text TEXT | --file PATH) [--project DIR] [--claude-dir DIR] [--write]")
	}
	switch *from {
	case "":
	case "-":
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		*text = string(b)
	default:
		b, err := os.ReadFile(*from)
		if err != nil {
			return err
		}
		*text = string(b)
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
	o, err := coach.Reword(ids[0], *text, opt)
	if err != nil {
		return err
	}
	printOutcomes(w, []coach.Outcome{o}, *write, nil)
	return nil
}
