package coach

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ManagedHeading is the one CLAUDE.md heading apply writes under.
const ManagedHeading = "## From weekly-insights coach"

// Record actions in applied.jsonl.
const (
	ActionApplied  = "applied"
	ActionReverted = "reverted"
	// ActionReworded is new words for an applied fix. A binary from before it
	// does not take the line for an apply, so it neither judges nor reverts
	// the fix.
	ActionReworded = "reworded"
)

// Options says where apply and revert read and write. Both directories are
// required; an empty one is refused rather than guessed.
type Options struct {
	// ClaudeDir holds the CLAUDE.md and settings.json a proposal changes.
	ClaudeDir string
	// ReportsDir is the tool's reports directory; backups and applied.jsonl
	// go under its coach/ directory.
	ReportsDir string
	// Label and Days are the snapshot window the proposals came from, for
	// the record.
	Label string
	Days  int
	// Project, when set, is the cleaned absolute project directory whose
	// CLAUDE.md a project proposal changes. With it only proposals for this
	// project are applied and only its records reverted; without it, none.
	Project string
	// Write applies the change. Without it nothing is written anywhere.
	Write bool
	// Now is the clock; zero means time.Now.
	Now time.Time
}

func (o Options) now() time.Time {
	if o.Now.IsZero() {
		return time.Now().UTC()
	}
	return o.Now.UTC()
}

// Outcome is what apply or revert did, or would do, to one target.
type Outcome struct {
	ID   string
	Path string
	// Diff is the exact change as a unified diff; empty when Note is set.
	Diff string
	// Note says why nothing changes.
	Note string
	// BlockOnly says the revert takes out this fix and leaves the rest of a
	// file that changed since.
	BlockOnly bool
	// Backup and SHA256 are set once a change is written.
	Backup string
	SHA256 string
}

// Record is one line of applied.jsonl.
type Record struct {
	Action     string     `json:"action"`
	ID         string     `json:"id"`
	Rule       string     `json:"rule,omitempty"`
	Target     string     `json:"target"`
	AppliedAt  *time.Time `json:"applied_at,omitempty"`
	RevertedAt *time.Time `json:"reverted_at,omitempty"`
	RewordedAt *time.Time `json:"reworded_at,omitempty"`
	// TrackedAt and UntrackedAt are when coach track and coach untrack ran, in
	// tracked.jsonl only. There AppliedAt is the day the line counts from,
	// Title names the problem, Change is the line and Original the rule's text.
	TrackedAt   *time.Time `json:"tracked_at,omitempty"`
	UntrackedAt *time.Time `json:"untracked_at,omitempty"`
	Label       string     `json:"label,omitempty"`
	Days        int        `json:"days,omitempty"`
	// Title and Change are the proposal's, so a later check can measure it.
	Title  string `json:"title,omitempty"`
	Change string `json:"change,omitempty"`
	// Original is the change apply wrote, on a reworded record: it says what
	// the fix is measured by, whatever its words are now.
	Original string `json:"original,omitempty"`
	// ByHand says a reworded record took over words a person wrote in the file.
	// Comment is the fix's comment there, which accepting them left as it was.
	ByHand  bool   `json:"by_hand,omitempty"`
	Comment string `json:"comment,omitempty"`
	// edited is the words in the file when they are not Change. InPlace sets it.
	edited string
	// Baseline is the proposal's evidence numbers when it was applied, so a
	// later run can compare against them. Quotes and session IDs are left out.
	Baseline *Evidence `json:"baseline,omitempty"`
	// Backup is the file as it was before the write; empty when apply created
	// the file. A revert that restores a backup names that one again.
	// AppliedCopy is the file right after an apply.
	Backup      string `json:"backup,omitempty"`
	AppliedCopy string `json:"applied_copy,omitempty"`
	// SHA256 is the target's hash after this action; empty when it removed it.
	SHA256 string `json:"sha256"`
	// Source and Metric are the proposal's, so a drafted fix can be measured
	// against the gap it answers.
	Source string  `json:"source,omitempty"`
	Metric *Metric `json:"metric,omitempty"`
	// Project is the project directory of a project fix, as its proposal
	// names it; empty for a global fix. Global readers never see these.
	Project string `json:"project,omitempty"`
}

// LoadProposals reads the named proposals file, or the newest one under
// <reportsDir>/coach when file is empty, and returns it with its path.
func LoadProposals(reportsDir, file string) (Result, string, error) {
	if file == "" {
		if reportsDir == "" {
			return Result{}, "", errors.New("reports directory is empty")
		}
		dir := filepath.Join(reportsDir, "coach")
		var err error
		if file, err = newestProposals(dir); err != nil {
			return Result{}, "", err
		}
		if file == "" {
			return Result{}, "", fmt.Errorf("no proposals in %s; run weekly-insights coach first", dir)
		}
	}
	b, err := os.ReadFile(file)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = &fs.PathError{Op: pe.Op, Path: Printable(pe.Path), Err: pe.Err}
		}
		return Result{}, "", err
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return Result{}, "", fmt.Errorf("reading %s: %w", Printable(file), err)
	}
	return r, file, nil
}

func newestProposals(dir string) (string, error) {
	names, err := filepath.Glob(filepath.Join(dir, "proposals-*.json"))
	if err != nil {
		return "", err
	}
	best, bestTime := "", time.Time{}
	for _, n := range names {
		fi, err := os.Stat(n)
		if err != nil {
			continue
		}
		if best == "" || fi.ModTime().After(bestTime) || (fi.ModTime().Equal(bestTime) && n > best) {
			best, bestTime = n, fi.ModTime()
		}
	}
	return best, nil
}

// ProjectKey names a project's proposals directory under coach/projects: the
// first 12 hex characters of the sha256 of its cleaned path.
func ProjectKey(dir string) string {
	h := sha256.Sum256([]byte(filepath.Clean(dir)))
	return hex.EncodeToString(h[:])[:12]
}

// LoadProjectProposals is LoadProposals for one project: the named file, or
// the newest under <reportsDir>/coach/projects/<ProjectKey(project)> when file
// is empty. A file whose proposals are for another project, or for none, is
// refused either way.
func LoadProjectProposals(reportsDir, project, file string) (Result, string, error) {
	if project == "" {
		return Result{}, "", errors.New("project is empty")
	}
	if file == "" {
		if reportsDir == "" {
			return Result{}, "", errors.New("reports directory is empty")
		}
		dir := filepath.Join(reportsDir, "coach", "projects", ProjectKey(project))
		var err error
		if file, err = newestProposals(dir); err != nil {
			return Result{}, "", err
		}
		if file == "" {
			return Result{}, "", fmt.Errorf("no proposals for %s in %s; run weekly-insights coach --project %s first", project, dir, project)
		}
	}
	r, path, err := LoadProposals(reportsDir, file)
	if err != nil {
		return Result{}, "", err
	}
	if r.Project != project {
		owner := r.Project
		if owner == "" {
			owner = "no project (global proposals)"
		}
		return Result{}, "", fmt.Errorf("%s holds proposals for %s, not %s", Printable(path), Printable(owner), project)
	}
	return r, path, nil
}

// LabelOf is the snapshot label in a proposals file name
// (proposals-<days>d-<label>.json), or "" for any other name.
func LabelOf(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), ".json")
	rest, ok := strings.CutPrefix(name, "proposals-")
	if !ok {
		return ""
	}
	_, label, ok := strings.Cut(rest, "d-")
	if !ok {
		return ""
	}
	return label
}

// DaysOf is the window length in a proposals file name, or 0.
func DaysOf(path string) int {
	rest, _ := strings.CutPrefix(filepath.Base(path), "proposals-")
	d, _, ok := strings.Cut(rest, "d-")
	if !ok {
		return 0
	}
	n, _ := strconv.Atoi(d)
	return n
}

// Select returns the proposals with the given IDs, in the order named. An
// unknown ID is an error that lists the valid ones.
func Select(ps []Proposal, ids []string) ([]Proposal, error) {
	byID := map[string]Proposal{}
	for _, p := range ps {
		byID[p.ID] = p
	}
	var out []Proposal
	for _, id := range ids {
		p, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("unknown proposal ID %q; valid IDs: %s", id, strings.Join(sortedKeys(byID), ", "))
		}
		out = append(out, p)
	}
	return out, nil
}

// Apply applies each proposal in turn. Without opt.Write it only computes
// the diffs. With it, each change is backed up, written and recorded before
// the next one starts, so a failure leaves every earlier one complete.
func Apply(ps []Proposal, opt Options) ([]Outcome, error) {
	if opt.ClaudeDir == "" {
		return nil, errors.New("the Claude config directory is empty")
	}
	if opt.ReportsDir == "" {
		return nil, errors.New("reports directory is empty")
	}
	return locked(opt, func() ([]Outcome, error) { return applyEach(ps, opt) })
}

func applyEach(ps []Proposal, opt Options) ([]Outcome, error) {
	now := opt.now()
	var out []Outcome
	for _, p := range ps {
		o, err := applyOne(p, opt, now)
		if err != nil {
			return out, fmt.Errorf("%s: %w", p.ID, err)
		}
		out = append(out, o)
	}
	return out, nil
}

func applyOne(p Proposal, opt Options, now time.Time) (Outcome, error) {
	// Re-checked here, before any diff: a proposals file is plain JSON on
	// disk, and an edited one must not reach CLAUDE.md or settings.json.
	if err := Validate(p); err != nil {
		return Outcome{}, fmt.Errorf("refusing an invalid proposal: %w", err)
	}
	var name, path string
	var err error
	switch p.Target {
	case TargetClaudeMD, TargetSettingsAllow:
		name = "CLAUDE.md"
		if p.Target == TargetSettingsAllow {
			name = "settings.json"
		}
		if opt.Project != "" {
			return Outcome{}, fmt.Errorf("%s targets the global %s; run coach apply without --project", p.ID, name)
		}
		path, err = resolveTarget(opt.ClaudeDir, name)
	case TargetProjectClaudeMD:
		name = "CLAUDE.md"
		switch {
		case opt.Project == "":
			return Outcome{}, fmt.Errorf("project proposals need --project %s", p.Project)
		case p.Project != opt.Project:
			return Outcome{}, fmt.Errorf("%s is a proposal for %s, not %s", p.ID, p.Project, opt.Project)
		}
		// Resolved before any read or diff, so a refused target shows nothing.
		path, err = resolveProjectTarget(opt.Project, opt.ClaudeDir)
	default:
		return Outcome{}, fmt.Errorf("unknown target %q", p.Target)
	}
	if err != nil {
		return Outcome{}, err
	}
	if opt.Write {
		dropLeftovers(path, opt.ReportsDir)
	}
	cur, mode, exists, err := readTarget(path)
	if err != nil {
		return Outcome{}, err
	}
	var next []byte
	var note string
	if p.Target != TargetSettingsAllow {
		next, note = appendClaudeMD(string(cur), p, now.Format("2006-01-02"))
	} else if next, note, err = addAllow(cur, p.Change); err != nil {
		return Outcome{}, fmt.Errorf("%s: %w", path, err)
	}
	o := Outcome{ID: p.ID, Path: path, Note: note}
	if note != "" {
		return o, nil
	}
	from := "a/" + name
	if !exists {
		from = "/dev/null"
	}
	o.Diff = unifiedDiff(from, "b/"+name, cur, next)
	if !opt.Write {
		return o, nil
	}
	base := p.Evidence
	base.Quotes, base.SessionIDs = nil, nil
	c := change{target: path, cur: cur, exists: exists, next: next, mode: mode}
	o.SHA256 = hashHex(next)
	o.Backup, err = c.save(p.ID, name, name+".applied", now, opt, func(backup, applied string) Record {
		return Record{
			Action: ActionApplied, ID: p.ID, Rule: p.Rule, Target: path, AppliedAt: &now,
			Label: opt.Label, Days: opt.Days, Title: p.Title, Change: p.Change, Baseline: &base, Backup: backup, AppliedCopy: applied, SHA256: o.SHA256,
			Source: p.Source, Metric: p.Metric, Project: p.Project,
		}
	})
	return o, err
}

// Revert undoes the last apply of id. While the target still hashes to what
// apply wrote it restores the backup (or removes a file apply created); once
// anything else in the file changed it takes out this fix alone, and refuses
// when the fix itself is not as apply left it. With
// opt.Project it reverts only that project's fixes, and only while the
// project's CLAUDE.md still resolves to the file the record names.
func Revert(id string, opt Options) (Outcome, error) {
	return locked(opt, func() (Outcome, error) { return revert(id, opt) })
}

func revert(id string, opt Options) (Outcome, error) {
	last, o, err := standing(id, "revert", opt)
	if err != nil {
		return o, err
	}
	cur, mode, exists, err := readTarget(last.Target)
	if err != nil {
		return o, err
	}
	if !exists {
		return o, fmt.Errorf("refusing to revert %s: %s changed after it was applied; the edits since:\n%s", id, last.Target, editsSince(*last, nil))
	}
	if err := notSymlink(last.Target); err != nil {
		return o, fmt.Errorf("refusing to revert %s: %w", id, err)
	}
	// The backup of a rewording holds the words before it, not the file
	// without the fix.
	if last.Action == ActionReworded || hashHex(cur) != last.SHA256 {
		return revertBlock(o, *last, cur, mode, opt)
	}
	var want []byte
	to := "b/" + filepath.Base(last.Target)
	if last.Backup == "" {
		to = "/dev/null"
	} else if want, err = os.ReadFile(last.Backup); err != nil {
		return o, err
	}
	o.Diff = unifiedDiff("a/"+filepath.Base(last.Target), to, cur, want)
	if !opt.Write {
		return o, nil
	}
	c := change{target: last.Target, cur: cur, exists: true, next: want, remove: last.Backup == "", mode: mode}
	if !c.remove {
		o.SHA256 = hashHex(want)
	}
	return revertTo(c, o, *last, opt)
}

// standing is the last record of a fix that is still applied, in opt.Project
// or global, and the outcome that names its file. verb is the command that
// asks, for the errors.
func standing(id, verb string, opt Options) (*Record, Outcome, error) {
	recs, err := allRecords(opt.ReportsDir)
	if err != nil {
		return nil, Outcome{}, err
	}
	var last, elsewhere *Record
	for i := range recs {
		switch {
		case recs[i].ID != id:
		case recs[i].Project == opt.Project:
			last = &recs[i]
		default:
			elsewhere = &recs[i]
		}
	}
	if last == nil {
		if opt.Project == "" && elsewhere != nil {
			return nil, Outcome{}, fmt.Errorf("%s is a fix for project %s; run coach %s --project %s %s",
				id, elsewhere.Project, verb, elsewhere.Project, id)
		}
		if err := notYours(opt.ReportsDir, id, verb); err != nil {
			return nil, Outcome{}, err
		}
		return nil, Outcome{}, fmt.Errorf("no applied record for %s", id)
	}
	if last.Action != ActionApplied && last.Action != ActionReworded {
		return nil, Outcome{}, fmt.Errorf("%s is already reverted", id)
	}
	o := Outcome{ID: id, Path: last.Target}
	if opt.Project != "" {
		target, err := resolveProjectTarget(opt.Project, opt.ClaudeDir)
		if err != nil {
			return nil, o, fmt.Errorf("refusing to %s %s: %w", verb, id, err)
		}
		if target != last.Target {
			return nil, o, fmt.Errorf("refusing to %s %s: %s/CLAUDE.md now resolves to %s, not %s",
				verb, id, opt.Project, target, last.Target)
		}
	}
	if opt.Write {
		dropLeftovers(last.Target, opt.ReportsDir)
	}
	return last, o, nil
}

// Records reads the global fixes in applied.jsonl, in order: every line that
// names no project. A missing file is no records. Global check, history and
// learned ranking, drafts and the week bundle all read this, so project fixes
// never reach them.
func Records(reportsDir string) ([]Record, error) {
	return filterRecords(reportsDir, "")
}

// ProjectRecords reads the lines of applied.jsonl for one project, in order.
func ProjectRecords(reportsDir, project string) ([]Record, error) {
	if project == "" {
		return nil, errors.New("project is empty")
	}
	return filterRecords(reportsDir, project)
}

func filterRecords(reportsDir, project string) ([]Record, error) {
	all, err := allRecords(reportsDir)
	if err != nil {
		return nil, err
	}
	var out []Record
	for _, r := range all {
		if r.Project == project {
			out = append(out, r)
		}
	}
	return out, nil
}

// allRecords reads every line of applied.jsonl, global and project alike.
func allRecords(reportsDir string) ([]Record, error) {
	return readRecords(reportsDir, appliedFile)
}

func readRecords(reportsDir, name string) ([]Record, error) {
	if reportsDir == "" {
		return nil, errors.New("reports directory is empty")
	}
	f, err := os.Open(filepath.Join(reportsDir, "coach", name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		out = append(out, r)
	}
	return out, sc.Err()
}

// appliedFile holds what was applied, reworded and reverted, under
// <reportsDir>/coach.
const appliedFile = "applied.jsonl"

// appendRecord appends r to a file of records, or leaves that file as it was:
// with half a line at its end none of it could be read. It needs the lock, or
// it could cut off the line of another command.
func appendRecord(reportsDir, name string, r Record) error {
	path := filepath.Join(reportsDir, "coach", name)
	size := int64(0)
	fi, err := os.Stat(path)
	switch {
	case err == nil:
		size = fi.Size()
	case !errors.Is(err, fs.ErrNotExist):
		// With a size not known, cutting could take every line.
		return err
	}
	if err = appendJSONL(reportsDir, name, r); err == nil {
		return nil
	}
	if fi, statErr := os.Stat(path); statErr == nil && fi.Size() > size {
		if cut := os.Truncate(path, size); cut != nil {
			return fmt.Errorf("%w; half a line is left at the end of %s: %w", err, path, cut)
		}
	}
	return err
}

// appendJSONL appends v as one line to <reportsDir>/coach/<name>, owner-only.
func appendJSONL(reportsDir, name string, v any) error {
	path := filepath.Join(reportsDir, "coach", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("refusing to append to %s: it is a symlink", path)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// resolveTarget is the path to read and write for name in dir. A symlink is
// followed only while it stays inside dir, so the link itself survives.
func resolveTarget(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return "", err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return p, nil
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("resolving %s: %w", p, err)
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("refusing %s: it is a symlink to %s, outside %s", p, real, dir)
	}
	return real, nil
}

// resolveProjectTarget is the real path of project's CLAUDE.md, the file a
// project fix reads and writes. The project is resolved first, so a symlink
// to the Claude config directory is caught; then the file is resolved as the
// global one is, within the real project; and a file that is the global
// CLAUDE.md under another name, a hard link included, is refused.
func resolveProjectTarget(project, claudeDir string) (string, error) {
	if claudeDir == "" {
		return "", errors.New("the Claude config directory is empty")
	}
	real, err := filepath.EvalSymlinks(project)
	if err != nil {
		return "", fmt.Errorf("resolving --project %s: %w", project, err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("--project %s is not a directory", project)
	}
	if realClaude, err := filepath.EvalSymlinks(claudeDir); err == nil {
		if ci, err := os.Stat(realClaude); err == nil && os.SameFile(fi, ci) {
			return "", fmt.Errorf("--project %s resolves to the Claude config directory %s: its CLAUDE.md is the global one", project, realClaude)
		}
	}
	target, err := resolveTarget(real, "CLAUDE.md")
	if err != nil {
		return "", err
	}
	ti, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return target, nil
	}
	if err != nil {
		return "", err
	}
	if gi, err := os.Stat(filepath.Join(claudeDir, "CLAUDE.md")); err == nil && os.SameFile(ti, gi) {
		return "", fmt.Errorf("refusing %s: it is the global CLAUDE.md", target)
	}
	return target, nil
}

// readTarget returns the file, its mode (0600 for a file not there yet) and
// whether it exists.
func readTarget(path string) ([]byte, os.FileMode, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, 0, false, err
	}
	return b, fi.Mode().Perm(), true, nil
}

// appendClaudeMD adds p's block at the end of the managed section, creating
// the heading once. Existing text is never edited or reordered; at most a
// newline is added so the block starts on a line of its own.
func appendClaudeMD(cur string, p Proposal, day string) ([]byte, string) {
	if strings.Contains(cur, managedMarker(p.ID)) {
		return nil, "already applied: CLAUDE.md carries its marker"
	}
	if f := fold(p.Change); f != "" && strings.Contains(fold(cur), f) {
		return nil, "already present: CLAUDE.md already has this text"
	}
	block := managedBlock(p.ID, p.Rule, day, p.Change)
	at := managedEnd(cur)
	if at < 0 {
		if cur != "" {
			cur = withBlankLine(cur)
		}
		return []byte(cur + ManagedHeading + "\n\n" + block), ""
	}
	s := withBlankLine(cur[:at]) + block
	if at < len(cur) {
		s += "\n" + cur[at:]
	}
	return []byte(s), ""
}

// managedPrefix opens the comment of every fix.
const managedPrefix = "<!-- weekly-insights:"

// managedMarker opens the comment above the block of the fix with this ID.
func managedMarker(id string) string {
	return managedPrefix + id + " "
}

// managedBlock is what apply writes for one fix: its comment, then its change.
func managedBlock(id, rule, day, change string) string {
	tag := ""
	if rule == RuleDrafted {
		tag = " model-drafted"
	}
	return managedMarker(id) + day + tag + " -->\n" + strings.TrimRight(change, "\n") + "\n"
}

// block is the fix as this record says it stands in its file. The comment
// keeps the day of the apply and gains the day of the last rewording.
func (r Record) block() string {
	if r.Comment != "" {
		return r.Comment + "\n" + r.Change + "\n"
	}
	b := managedBlock(r.ID, r.Rule, r.AppliedAt.UTC().Format("2006-01-02"), r.Change)
	if r.RewordedAt == nil {
		return b
	}
	return strings.Replace(b, " -->", " reworded "+r.RewordedAt.UTC().Format("2006-01-02")+" -->", 1)
}

// endsManagedSection says whether line is a level 1 or 2 heading.
func endsManagedSection(line string) bool {
	return strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ")
}

// managedEnd is where the managed section ends: the start of the next level
// 1 or 2 heading after it, else the end of the file. It is -1 when the file
// has no managed heading.
func managedEnd(s string) int {
	found := false
	for off := 0; off < len(s); {
		next := len(s)
		if i := strings.IndexByte(s[off:], '\n'); i >= 0 {
			next = off + i + 1
		}
		line := strings.TrimRight(s[off:next], "\r\n")
		if found && endsManagedSection(line) {
			return off
		}
		if line == ManagedHeading {
			found = true
		}
		off = next
	}
	if found {
		return len(s)
	}
	return -1
}

func withBlankLine(s string) string {
	switch {
	case strings.HasSuffix(s, "\n\n"):
		return s
	case strings.HasSuffix(s, "\n"):
		return s + "\n"
	}
	return s + "\n\n"
}

func hashHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
