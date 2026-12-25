package coach

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/safeio"
)

// Reword puts text in place of the words of an applied CLAUDE.md fix and
// leaves every other byte of the file. The ID and the first baseline stay, so
// the fix is still measured by what it was applied for, and the windows from
// now on count for the new words. It refuses what revert refuses.
func Reword(id, text string, opt Options) (Outcome, error) {
	last, o, err := standing(id, "reword", opt)
	if err != nil {
		return o, err
	}
	refuse := func(err error) (Outcome, error) {
		return Outcome{ID: id, Path: last.Target}, fmt.Errorf("refusing to reword %s: %w", id, err)
	}
	if _, ok := allowKey(last.Change); ok {
		return refuse(errors.New("it is an allow rule, whose words are the rule itself: revert it and apply another"))
	}
	if last.Change == "" || last.AppliedAt == nil {
		return refuse(errors.New("its record is too old to say which lines are the fix"))
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		return refuse(errors.New("the new text is empty"))
	}
	if err := validClaudeMD(text); err != nil {
		return refuse(fmt.Errorf("the new text cannot be used: %w", err))
	}
	if fold(text) == fold(last.Change) {
		return refuse(errors.New("the new text says the same as the fix does now"))
	}
	if err := notSymlink(last.Target); err != nil {
		return refuse(err)
	}
	cur, mode, _, err := readTarget(last.Target)
	if err != nil {
		return refuse(err)
	}
	now := opt.now()
	rec := last.reworded(text, now)
	next, err := replaceBlock(string(cur), *last, rec)
	if err != nil {
		return refuse(err)
	}
	name := filepath.Base(last.Target)
	o.Diff = unifiedDiff("a/"+name, "b/"+name, cur, next)
	if !opt.Write {
		return o, nil
	}
	dir := filepath.Join(opt.ReportsDir, "coach", "backups", now.Format("20060102T150405Z"), id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return o, fmt.Errorf("creating %s: %w", dir, err)
	}
	backup := unusedPath(filepath.Join(dir, name+".before-reword"))
	if err := safeio.WriteFile(backup, cur, 0o600); err != nil {
		return o, err
	}
	rec.AppliedCopy = unusedPath(filepath.Join(dir, name+".reworded"))
	if err := safeio.WriteFile(rec.AppliedCopy, next, 0o600); err != nil {
		return o, err
	}
	beforeRewordWrite()
	if err := unchanged(last.Target, cur); err != nil {
		// A refusal leaves nothing behind. Remove spares a directory in use.
		os.Remove(backup)
		os.Remove(rec.AppliedCopy)
		os.Remove(dir)
		os.Remove(filepath.Dir(dir))
		return refuse(err)
	}
	if err := safeio.WriteFile(last.Target, next, mode); err != nil {
		return o, err
	}
	o.Backup, o.SHA256 = backup, hashHex(next)
	rec.Backup, rec.SHA256 = backup, o.SHA256
	return o, appendRecord(opt.ReportsDir, rec)
}

// reworded is the record of new words for r's fix.
func (r Record) reworded(text string, now time.Time) Record {
	r.Original = r.measured()
	r.Action, r.RewordedAt, r.Change = ActionReworded, &now, text
	r.ByHand, r.Comment = false, ""
	return r
}

// beforeRewordWrite is replaced in tests that edit the file at the last moment.
var beforeRewordWrite = func() {}

// unchanged refuses a target that is no longer the file the diff was made from.
func unchanged(target string, cur []byte) error {
	if err := notSymlink(target); err != nil {
		return err
	}
	b, err := os.ReadFile(target)
	if err != nil {
		return err
	}
	if !bytes.Equal(b, cur) {
		return fmt.Errorf("%s changed while this ran; run it again", target)
	}
	return nil
}

// unusedPath is path, numbered when an earlier change in the same second has it.
func unusedPath(path string) string {
	for p, n := path, 2; ; n++ {
		if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
			return p
		}
		p = fmt.Sprintf("%s-%d", path, n)
	}
}

// replaceBlock puts rec's block where last's is in cur.
func replaceBlock(cur string, last, rec Record) ([]byte, error) {
	lines, start, end, err := findBlock(cur, last)
	if err != nil {
		return nil, fmt.Errorf("%s changed after it was applied: %w", last.Target, err)
	}
	block := rec.block()
	if !strings.HasSuffix(lines[end-1], "\n") {
		block = strings.TrimSuffix(block, "\n")
	}
	head, tail := strings.Join(lines[:start], ""), strings.Join(lines[end:], "")
	for _, rest := range []string{head, tail} {
		if strings.Contains(fold(rest), fold(rec.Change)) {
			return nil, errors.New("the new text is already elsewhere in the file")
		}
	}
	return []byte(head + block + tail), nil
}

// Since is when the words now in the file were written: the last rewording,
// else the apply. What happened before it is not about them.
func (r Record) Since() time.Time {
	if r.RewordedAt != nil {
		return *r.RewordedAt
	}
	return *r.AppliedAt
}

// measured is the change that says what the fix counts.
func (r Record) measured() string {
	if r.Original != "" {
		return r.Original
	}
	return r.Change
}

// InPlace is the active fixes that are in the files, by ID, those whose words
// were edited by hand included.
func InPlace(recs []Record, files Files) map[string]Record {
	out := map[string]Record{}
	for _, r := range Active(recs) {
		r.edited = editedWords(r, files.ClaudeMD)
		if ok, _ := StillPresent(r, files); ok || r.edited != "" {
			out[r.ID] = r
		}
	}
	return out
}

// DropReplacedWords takes out of verdicts those on words a rewording replaced.
func DropReplacedWords(verdicts map[string]Verdict, recs []Record) {
	for _, r := range Active(recs) {
		if v, ok := verdicts[r.ID]; ok && r.RewordedAt != nil && v.CheckedAt.Before(*r.RewordedAt) {
			delete(verdicts, r.ID)
		}
	}
}

// AddEarlierWords gives the verdict on a reworded fix the verdicts its earlier
// words ended with.
func AddEarlierWords(vs []Verdict, recs []Record, all []Verdict) {
	for i := range vs {
		if !vs[i].Reworded {
			continue
		}
		var own []Record
		for _, r := range recs {
			if r.ID == vs[i].ID {
				own = append(own, r)
			}
		}
		sortRecords(own)
		var about []Verdict
		for _, v := range all {
			if v.ID == vs[i].ID {
				about = append(about, v)
			}
		}
		es := episodes(own, about)
		first := len(es) - 1
		for first > 0 && es[first].Reworded {
			first--
		}
		vs[i].Earlier = es[first : len(es)-1]
	}
}

// earlierText is what became of words that were reworded since.
func (e Episode) earlierText() string {
	return fmt.Sprintf("words of %s, reworded %s: %s", e.AppliedAt.Format("2006-01-02"), e.ClosedAt.Format("2006-01-02"), e.outcomeText())
}

func (e Episode) outcomeText() string {
	if e.Verdict == nil {
		return e.Outcome
	}
	return e.Outcome + ", " + e.Verdict.Reason
}

// nextCommands is what changes a fix that is still in its file, where applying
// it again does nothing.
func nextCommands(r Record) []string {
	project := ""
	if r.Project != "" {
		project = " --project " + ShellQuote(r.Project)
	}
	revert := "weekly-insights coach revert " + r.ID + project
	if _, ok := allowKey(r.Change); ok {
		return []string{revert}
	}
	return []string{"weekly-insights coach reword " + r.ID + project + " --text '- NEW WORDS'", revert}
}

// rewordedFrom is the fix in the files, reworded or edited by hand, whose first
// words are p's: p's own, or for a project without one a global one.
func rewordedFrom(p Proposal, inPlace map[string]Record) (Record, bool) {
	other := func(r Record) bool { return r.RewordedAt != nil || r.edited != "" }
	if r, ok := inPlace[p.ID]; ok {
		return r, other(r)
	}
	for _, id := range sortedKeys(inPlace) {
		if r := inPlace[id]; other(r) && fold(r.measured()) == fold(p.Change) {
			return r, true
		}
	}
	return Record{}, false
}

// StatusText is the status as it is printed.
func (p Proposal) StatusText() string {
	if p.Edited {
		return OutcomeEdited
	}
	s := p.Status
	switch len(p.Next) {
	case 0:
	case 1:
		s = "revert"
	default:
		s = "reword or revert"
	}
	if p.RewordedAt != nil {
		s += ", reworded " + p.RewordedAt.Format("2006-01-02")
	}
	return s
}

// words is what the fix says: in the file once reworded, else as proposed.
func (p Proposal) words() string {
	if p.Words != "" {
		return p.Words
	}
	return p.Change
}
