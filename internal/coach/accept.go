package coach

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Acceptance is what Accept recorded, or would.
type Acceptance struct {
	ID   string
	Path string
	// Was is the words on record, and Block the lines now in the file that are
	// taken to be the fix, its comment first.
	Was   string
	Block string
}

// Accept makes the words a person gave a CLAUDE.md fix by hand its words on
// record, and never writes the file. The record is that of a rewording at this
// moment: when the edit was made is not known, so only windows that start
// later count for the new words.
func Accept(id string, opt Options) (Acceptance, error) {
	return locked(opt, func() (Acceptance, error) { return accept(id, opt) })
}

func accept(id string, opt Options) (Acceptance, error) {
	last, _, err := standing(id, "accept", opt)
	if err != nil {
		return Acceptance{}, err
	}
	refuse := func(err error) (Acceptance, error) {
		return Acceptance{}, fmt.Errorf("refusing to accept %s: %w", id, err)
	}
	if _, ok := allowKey(last.Change); ok {
		return refuse(errors.New("it is an allow rule, whose words are the rule itself"))
	}
	if last.Change == "" || last.AppliedAt == nil {
		return refuse(errors.New("its record is too old to say which lines are the fix"))
	}
	if err := notSymlink(last.Target); err != nil {
		return refuse(err)
	}
	cur, mode, _, err := readTarget(last.Target)
	if err != nil {
		return refuse(err)
	}
	b := blockOf(string(cur), id)
	if b.comments != 1 {
		return refuse(fmt.Errorf("its comment is in %s %s, not once", last.Target, plural(b.comments, "time", "times")))
	}
	comment, words, _ := strings.Cut(b.text, "\n")
	words = strings.TrimSuffix(words, "\n")
	if fold(words) == "" {
		return refuse(errors.New("there are no words under its comment, so the fix is removed"))
	}
	if err := validByHand(b.text); err != nil {
		return refuse(err)
	}
	if want, _, _ := strings.Cut(last.block(), "\n"); comment != want {
		return refuse(fmt.Errorf("its comment was changed too; put it back as\n%s", want))
	}
	if words == strings.TrimRight(last.Change, "\n") {
		return refuse(errors.New("nothing changed: its words are the ones on record"))
	}
	a := Acceptance{ID: id, Path: last.Target, Was: last.Change, Block: b.text}
	if !opt.Write {
		return a, nil
	}
	beforeWrite()
	if err := (change{target: last.Target, cur: cur, exists: true, mode: mode}).unchanged(); err != nil {
		return refuse(runAgain(err))
	}
	now := opt.now()
	rec := last.reworded(words, now)
	// Nothing is written to the file, so there is no backup of it.
	rec.ByHand, rec.Comment, rec.Backup, rec.SHA256 = true, comment, "", hashHex(cur)
	return a, appendRecord(opt.ReportsDir, appliedFile, rec)
}

// validByHand says whether the record can hold a block edited by hand and
// revert can take it out whole. A person may write more than a proposal may.
func validByHand(block string) error {
	_, words, _ := strings.Cut(block, "\n")
	switch {
	case !utf8.ValidString(block):
		return errors.New("its block is not valid UTF-8")
	case strings.ContainsFunc(block, func(r rune) bool { return r != '\n' && r != '\t' && unicode.IsControl(r) }):
		return errors.New("its block holds a control character, as Windows line ends do")
	case strings.Contains(words, "```") || strings.Contains(words, "~~~"):
		return errors.New("its words hold a code fence, which may go on after them")
	case detailsTag.MatchString(words):
		return errors.New("its words hold a <details> block, which may go on after them")
	case strings.Contains(words, "<!--") || strings.Contains(words, "-->"):
		return errors.New("its words hold an HTML comment marker")
	}
	return nil
}

// foundBlock is where the block of a fix is in a file.
type foundBlock struct {
	lines []string
	// comments is how often the fix's comment is there. The rest describes the
	// last one, and text every one.
	comments, start, end int
	text                 string
}

// blockOf finds the block of a fix: from its comment to the next blank line,
// coach comment or heading.
func blockOf(cur, id string) foundBlock {
	b := foundBlock{lines: splitLines(cur)}
	var text strings.Builder
	for i, l := range b.lines {
		if !strings.Contains(l, managedMarker(id)) {
			continue
		}
		b.comments++
		b.start, b.end = i, i+1
		for b.end < len(b.lines) && !endsBlock(b.lines[b.end:]) {
			b.end++
		}
		text.WriteString(strings.Join(b.lines[b.start:b.end], ""))
	}
	b.text = text.String()
	return b
}

var (
	detailsTag = regexp.MustCompile(`(?i)</?details`)
	// Headings as Markdown has them, indented by up to 3 spaces.
	heading   = regexp.MustCompile(`^ {0,3}#{1,6}([ \t\r\n]|$)`)
	underline = regexp.MustCompile(`^ {0,3}(=+|-+)[ \t\r\n]*$`)
	// A line under one of these is a rule or more text, not its underline.
	noTitle = regexp.MustCompile(`^([ \t>]|[-+*][ \t]|[0-9]+[.)][ \t])`)
)

// endsBlock says whether the first of lines is no part of the block above it.
func endsBlock(lines []string) bool {
	line := lines[0]
	return isBlank(line) || strings.Contains(line, managedPrefix) || heading.MatchString(line) ||
		(len(lines) > 1 && underline.MatchString(lines[1]) && !noTitle.MatchString(line))
}

// editedWords is the words under the comment of a fix when a person changed
// them, else empty. A change of spaces, case or marks alone is none.
func editedWords(rec Record, claudeMD string) string {
	b := blockOf(claudeMD, rec.ID)
	_, words, _ := strings.Cut(b.text, "\n")
	if f := fold(words); b.comments != 1 || rec.Change == "" || f == "" || f == fold(rec.Change) {
		return ""
	}
	return strings.TrimSuffix(words, "\n")
}

// acceptCommand takes the words now in the file as the fix.
func (r Record) acceptCommand() string {
	project := ""
	if r.Project != "" {
		project = " --project " + ShellQuote(r.Project)
	}
	return "weekly-insights coach accept " + r.ID + project
}
