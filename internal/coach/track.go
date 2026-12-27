package coach

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// Lines a person wrote and tracks are recorded apart from the coach's fixes, in
// files nothing else reads. So no ranking, draft or page can count them, and a
// binary from before coach track cannot take one for a fix and revert it.
const (
	trackedFile       = "tracked.jsonl"
	trackedChecksFile = "tracked-checks.jsonl"
)

// Record actions in tracked.jsonl.
const (
	ActionTracked   = "tracked"
	ActionUntracked = "untracked"
)

// Problem is something the rules already count, which a line can be tracked for.
type Problem struct {
	Name, Rule, Words string
	// change is the rule's own text for it, which is what Measure reads.
	change string
}

// Prefixes of the problems that name their own command or words.
const (
	deniedPrefix     = "denied:"
	correctionPrefix = "correction:"
)

// problemWords says in plain words what each fixed problem is.
var problemWords = map[string]string{
	taxonomy.FrictionUnverifiedClaim:    "said a task was done without showing that it works",
	taxonomy.FrictionUnsanctionedAction: "did something you had not asked for",
	taxonomy.FrictionIgnoredPreference:  "dropped a preference you had stated",
	"edit_before_read":                  "edited a file before reading it",
	"sleep_chain":                       "waited with sleep, which was blocked",
	"worktree_verify":                   "ran a command too complex to verify",
	"run_in_background":                 "ran a long command in the foreground, which was blocked",
	"zsh_word_splitting":                "relied on zsh splitting an unquoted variable",
	"zsh_equals":                        "used == unquoted in zsh",
	"parse_error":                       "ran a shell command that does not parse",
	"command_not_found":                 "ran a command that is not there",
	"no_such_file":                      "used a path that does not exist",
	"permission_denied":                 "ran a command that ended in Permission denied",
}

// Problems is every fixed problem, by rule and then by name.
func Problems() []Problem {
	var out []Problem
	add := func(name, rule, change string) {
		out = append(out, Problem{Name: name, Rule: rule, Words: problemWords[name], change: change})
	}
	for _, fr := range frictionRates {
		add(fr.label, RuleFriction, fr.change)
	}
	for _, k := range sortedKeys(harnessFixes) {
		add(k, RuleHarness, harnessFixes[k].change)
	}
	for _, k := range sortedKeys(shellFixes) {
		add(k, RuleShell, shellFixes[k].change)
	}
	return out
}

// ProblemsText is the table coach track --list prints.
func ProblemsText() string {
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "FOR\tRULE\tWHAT CLAUDE DID\tCOUNTED AS")
	for _, p := range Problems() {
		as := "failed calls"
		if p.Rule == RuleFriction {
			as = "times per session, from the facets"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", p.Name, p.Rule, p.Words, as)
	}
	fmt.Fprintf(tw, "'%sgit push'\t%s\tran that command, which the permission classifier denied\tfailed calls\n", deniedPrefix, RuleDenied)
	fmt.Fprintf(tw, "'%sYOUR WORDS'\t%s\tneeded that correction from you, in the words the facets quote\tsessions\n", correctionPrefix, RuleCorrection)
	tw.Flush()
	return b.String()
}

// FindProblem is the problem --for names.
func FindProblem(name string) (Problem, error) {
	name = strings.TrimSpace(name)
	if !printsPlain(name) {
		return Problem{}, errors.New("--for holds a control character or a byte that is not UTF-8")
	}
	for _, p := range Problems() {
		if p.Name == name {
			return p, nil
		}
	}
	if cmd, ok := strings.CutPrefix(name, deniedPrefix); ok {
		p := Problem{Name: name, Rule: RuleDenied, Words: "ran " + cmd + ", which the permission classifier denied", change: "- `" + cmd + "`"}
		if cmd == "" || commandKey(cmd) != cmd || deniedKey(p.change) != cmd {
			return Problem{}, fmt.Errorf("%s needs one command as the coach counts it, such as '%sls' or '%sgit push'", deniedPrefix, deniedPrefix, deniedPrefix)
		}
		return p, nil
	}
	if q, ok := strings.CutPrefix(name, correctionPrefix); ok {
		if fold(q) == "" {
			return Problem{}, fmt.Errorf("%s needs the words of the correction", correctionPrefix)
		}
		return Problem{Name: name, Rule: RuleCorrection, Words: "needed that correction from you", change: correctionChange(q)}, nil
	}
	return Problem{}, fmt.Errorf("no rule counts %q, so a line for it cannot be judged; --for takes one of these:\n%s", name, ProblemsText())
}

// printsPlain says whether s can be saved and printed as it is.
func printsPlain(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// lead is what stands before the text of a line in a quote or a list.
var lead = regexp.MustCompile("^(?:[ \\t]*(?:>|(?:[-*+]|[0-9]{1,9}[.)])[ \\t]))*[ \\t]*")

// uncommented is the lines of md without its HTML comments. "<!--" in code, in a
// line or in a fenced block, opens none.
func uncommented(md string) []string {
	lines := strings.Split(md, "\n")
	var fence string // the marks that opened the block this line is in
	var quoted, comment bool
	var indent int // of the list item the block is in
	for i, line := range lines {
		before := lead.FindString(line)
		text := strings.TrimSpace(line)
		if fence != "" && quoted && !strings.HasPrefix(text, ">") {
			fence = ""
		}
		if fence != "" && text != "" && len(line)-len(strings.TrimLeft(line, " \t")) < indent {
			fence = ""
		}
		if fence != "" {
			end := strings.TrimLeft(text, "> \t")
			if strings.HasPrefix(end, fence) && strings.Trim(end, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if marks := fenceMarks(line[len(before):]); marks != "" && !comment {
			fence, quoted, indent = marks, strings.Contains(before, ">"), 0
			if !quoted && strings.TrimSpace(before) != "" {
				indent = len(before)
			}
			continue
		}
		var shown strings.Builder
		for rest := line; rest != ""; {
			if comment {
				_, after, closed := strings.Cut(rest, "-->")
				comment, rest = !closed, after
				continue
			}
			if after, opens := strings.CutPrefix(rest, "<!--"); opens {
				comment, rest = true, after
				continue
			}
			n := max(1, codeSpan(rest))
			shown.WriteString(rest[:n])
			rest = rest[n:]
		}
		lines[i] = shown.String()
	}
	return lines
}

// fenceMarks is the marks with which text opens a fenced block, else empty.
func fenceMarks(text string) string {
	for _, c := range []string{"`", "~"} {
		info := strings.TrimLeft(text, c)
		if n := len(text) - len(info); n >= 3 && (c == "~" || !strings.Contains(info, c)) {
			return text[:n]
		}
	}
	return ""
}

// codeSpan is the length of the code that text starts with. Marks that nothing
// closes on the line are passed over as they are.
func codeSpan(text string) int {
	marks := len(text) - len(strings.TrimLeft(text, "`"))
	for i := marks; marks > 0 && i < len(text); {
		n := len(text[i:]) - len(strings.TrimLeft(text[i:], "`"))
		if n == marks {
			return i + n
		}
		i += max(1, n)
	}
	return marks
}

// likeLine is every line of a CLAUDE.md that says what text does, as it stands
// there, and the fix whose block one of them is in. A line that is commented out
// is no instruction and is passed over.
func likeLine(md, text string) (lines []string, inFix string) {
	shown := uncommented(md)
	raw := strings.SplitAfter(md, "\n")
	want, fix := fold(text), ""
	for i := range raw {
		if _, rest, ok := strings.Cut(raw[i], managedPrefix); ok {
			fix, _, _ = strings.Cut(rest, " ")
		} else if fix != "" && endsBlock(raw[i:]) {
			fix = ""
		}
		if want != "" && fold(shown[i]) == want {
			lines = append(lines, strings.TrimSpace(shown[i]))
			if fix != "" {
				inFix = fix
			}
		}
	}
	return lines, inFix
}

// NewTracked is the record of a line the person wrote, to be measured from from
// on. It has no baseline yet, and nothing is saved.
func NewTracked(text string, p Problem, from time.Time, opt Options) (Record, error) {
	refuse := func(format string, args ...any) (Record, error) {
		return Record{}, fmt.Errorf("refusing to track the line: "+format, args...)
	}
	text = strings.TrimSpace(text)
	switch {
	case strings.Contains(text, "\n"):
		return refuse("it is more than one line")
	case fold(text) == "":
		return refuse("it has no words")
	}
	var target string
	var err error
	if opt.Project != "" {
		target, err = resolveProjectTarget(opt.Project, opt.ClaudeDir)
	} else {
		target, err = resolveTarget(opt.ClaudeDir, "CLAUDE.md")
	}
	if err != nil {
		return refuse("%w", err)
	}
	cur, _, exists, err := readTarget(target)
	if err != nil {
		return refuse("%w", err)
	}
	if !exists {
		return refuse("there is no %s", target)
	}
	lines, inFix := likeLine(string(cur), text)
	switch {
	case len(lines) == 0:
		return refuse("no whole line of %s says that", target)
	case len(lines) > 1:
		return refuse("%d lines of %s say that, not one", len(lines), target)
	case inFix != "":
		return refuse("it is in the block of the fix %s, which coach check already judges", Printable(inFix))
	case !printsPlain(lines[0]):
		return refuse("it holds a control character or a byte that is not UTF-8")
	}
	now := opt.now()
	rec := Record{Action: ActionTracked, ID: trackedID(p, opt.Project, text), Rule: p.Rule, Target: target, TrackedAt: &now,
		AppliedAt: &from, Title: p.Name, Change: lines[0], Original: p.change, Project: opt.Project}
	all, err := TrackedRecords(opt.ReportsDir, opt.Project)
	if err != nil {
		return Record{}, err
	}
	for _, r := range ActiveTracked(all) {
		if r.ID == rec.ID {
			return refuse("it is tracked for that already, as %s; coach untrack stops that", r.ID)
		}
	}
	return rec, nil
}

// trackedID names a line, what it is for and where it is. It never equals the
// ID of a proposal, which hashes a rule name first.
func trackedID(p Problem, project, text string) string {
	h := sha256.Sum256([]byte("yours\x00" + p.Rule + "\x00" + fold(p.change) + "\x00" + project + "\x00" + fold(text)))
	return hex.EncodeToString(h[:6])
}

// WeekBefore is the last saved week that ended before from. A project's week
// is built again from its label, so for a project it ends with that day.
func WeekBefore(snaps []snapshot.Snapshot, from time.Time, project bool) (snapshot.Snapshot, bool) {
	var best snapshot.Snapshot
	var bestEnd time.Time
	for _, s := range snaps {
		if s.Window.Days != 7 {
			continue
		}
		day, err := time.Parse("2006-01-02", s.Window.Label)
		if err != nil {
			continue
		}
		end := day.Add(24*time.Hour - time.Second)
		if t, err := time.Parse(time.RFC3339, s.Window.End); err == nil && !project {
			end = t
		}
		if end.Before(from) && end.After(bestEnd) {
			best, bestEnd = s, end
		}
	}
	return best, !bestEnd.IsZero()
}

// ErrNoFacets is why a week with facets missing is no baseline for a correction.
var ErrNoFacets = errors.New("have no facets, and a correction is only counted in sessions that have them")

// SetBaseline counts the problem in the week before the line. It refuses a week
// that could never be compared, or whose files are gone: a low count of it
// would be an invented baseline. For the rates of R2 a part of the facets can
// speak for the week. R1 counts sessions, so it needs them all.
func (r *Record) SetBaseline(week snapshot.Snapshot, calls func(snapshot.Snapshot) Calls) error {
	if n := week.Sessions.Substantive; n < MinRateSessions {
		return fmt.Errorf("the week that ended %s has %d substantive sessions, fewer than %d", week.Window.Label, n, MinRateSessions)
	}
	lost := incomplete(*r, week, calls, Loss{})
	if lost != nil && r.Rule == RuleCorrection {
		return fmt.Errorf("in the week that ended %s, %d of %d sessions %w", lost.Window, lost.Expected-lost.Read, lost.Expected, ErrNoFacets)
	}
	if lost != nil && !lost.enough() {
		return fmt.Errorf("the week that ended %s cannot be counted: %s", lost.Window, lost.text())
	}
	wc, err := Measure(*r, week, func(s snapshot.Snapshot) []failures.Failure { return calls(s).Failures })
	if err != nil {
		return err
	}
	r.Label, r.Days = week.Window.Label, week.Window.Days
	r.Baseline = &Evidence{Count: wc.Count, Population: week.Sessions.Substantive, Weeks: []WeekCount{wc}}
	return nil
}

// BaselineText is the baseline in words, and whether it counted anything.
func (r Record) BaselineText() (string, bool) {
	wc := r.Baseline.Weeks[0]
	switch r.Rule {
	case RuleFriction:
		return num(wc.Rate) + " per session", wc.Rate > 0
	case RuleCorrection:
		return plural(wc.Count, "session", "sessions"), wc.Count > 0
	}
	return plural(wc.Count, "failed call", "failed calls"), wc.Count > 0
}

// SaveTracked appends the record NewTracked made of the line to tracked.jsonl,
// after it looked the line up again: counting the baseline takes a while, and
// the line may be edited, gone or tracked by now.
func SaveTracked(r Record, line string, p Problem, opt Options) error {
	_, err := locked(opt, func() (Record, error) {
		if again, err := NewTracked(line, p, *r.AppliedAt, opt); err != nil {
			return again, err
		}
		return r, appendRecord(opt.ReportsDir, trackedFile, r)
	})
	return err
}

// TrackedRecords reads the lines of tracked.jsonl for one project, or the global
// ones when project is empty.
func TrackedRecords(reportsDir, project string) ([]Record, error) {
	all, err := readRecords(reportsDir, trackedFile)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(r Record) bool { return r.Project != project }), nil
}

// ActiveTracked is the lines still tracked, the first tracked first.
func ActiveTracked(recs []Record) []Record {
	return slices.DeleteFunc(lastRecords(recs), func(r Record) bool { return r.Action != ActionTracked || r.AppliedAt == nil })
}

// Untrack stops measuring a line. It reads and writes no CLAUDE.md.
func Untrack(id string, opt Options) (Record, error) {
	return locked(opt, func() (Record, error) { return untrack(id, opt) })
}

func untrack(id string, opt Options) (Record, error) {
	all, err := readRecords(opt.ReportsDir, trackedFile)
	if err != nil {
		return Record{}, err
	}
	var last, elsewhere *Record
	for i := range all {
		switch {
		case all[i].ID != id:
		case all[i].Project == opt.Project:
			last = &all[i]
		default:
			elsewhere = &all[i]
		}
	}
	switch {
	case last == nil && elsewhere != nil && elsewhere.Project != "":
		return Record{}, fmt.Errorf("%s is a line of a project: add --project %s", id, ShellQuote(elsewhere.Project))
	case last == nil && elsewhere != nil:
		return Record{}, fmt.Errorf("%s is a line of the global CLAUDE.md: leave out --project", id)
	case last == nil:
		return Record{}, fmt.Errorf("%s is no line you track", id)
	case last.Action != ActionTracked:
		return Record{}, fmt.Errorf("%s is not tracked any more", id)
	case !opt.Write:
		return *last, nil
	}
	now := opt.now()
	return *last, appendRecord(opt.ReportsDir, trackedFile, Record{Action: ActionUntracked, ID: id, Rule: last.Rule, Target: last.Target,
		UntrackedAt: &now, Title: last.Title, Change: last.Change, Project: last.Project})
}

// isYours says whether id is a line the person tracks or tracked.
func isYours(reportsDir, id string) (bool, error) {
	recs, err := readRecords(reportsDir, trackedFile)
	return slices.ContainsFunc(recs, func(r Record) bool { return r.ID == id }), err
}

// notYours refuses to verb a line the person wrote. It is nil for any other ID.
func notYours(reportsDir, id, verb string) error {
	yours, err := isYours(reportsDir, id)
	if yours {
		return fmt.Errorf("refusing to %s %s: it is your own line, not a fix of the coach; coach untrack stops measuring it and leaves the file alone", verb, id)
	}
	return err
}

// AppendTrackedChecks saves the verdicts on tracked lines, global and project.
func AppendTrackedChecks(reportsDir string, vs []Verdict) error {
	return appendVerdicts(reportsDir, trackedChecksFile, vs)
}

// OwnLine is what became of one line the person tracks or tracked.
type OwnLine struct {
	ID   string `json:"id"`
	For  string `json:"for"`
	Rule string `json:"rule"`
	Line string `json:"line"`
	// Since is the day measuring starts.
	Since       time.Time  `json:"since"`
	UntrackedAt *time.Time `json:"untracked_at,omitempty"`
	// CheckedAt is the last check of the line since it was last tracked, also
	// when that one could not be measured and Outcome is of an earlier one.
	CheckedAt *time.Time `json:"checked_at,omitempty"`
	// Outcome is the latest verdict since the line was last tracked, passing
	// over an unmeasurable one as Episode does, else unchecked.
	Outcome string   `json:"outcome"`
	Verdict *Verdict `json:"verdict,omitempty"`
}

// OwnLines reads tracked.jsonl and its verdicts for one project, or the global
// lines when project is empty.
func OwnLines(reportsDir, project string) ([]OwnLine, error) {
	recs, err := TrackedRecords(reportsDir, project)
	if err != nil {
		return nil, err
	}
	vs, err := readVerdicts(filepath.Join(reportsDir, "coach", trackedChecksFile))
	if err != nil {
		return nil, err
	}
	var out []OwnLine
	at := map[string]int{}
	for _, r := range recs {
		i, seen := at[r.ID]
		if !seen {
			i = len(out)
			at[r.ID] = i
			out = append(out, OwnLine{})
		}
		if r.Action == ActionUntracked {
			out[i].UntrackedAt = r.UntrackedAt
			continue
		}
		if r.AppliedAt == nil || r.TrackedAt == nil {
			continue
		}
		l := OwnLine{ID: r.ID, For: r.Title, Rule: r.Rule, Line: r.Change, Since: r.AppliedAt.UTC(), Outcome: OutcomeUnchecked}
		var best, measured *Verdict
		for _, v := range vs {
			if v.ID != r.ID || v.CheckedAt.Before(*r.TrackedAt) {
				continue
			}
			if best == nil || laterVerdict(v, *best) {
				best = &v
			}
			if v.measured() && (measured == nil || laterVerdict(v, *measured)) {
				measured = &v
			}
		}
		if best != nil {
			l.CheckedAt = &best.CheckedAt
		}
		if best != nil && best.Outcome == OutcomeUnmeasurable && measured != nil {
			best = measured
		}
		if best != nil {
			l.Outcome, l.Verdict = best.Outcome, best
		}
		out[i] = l
	}
	return slices.DeleteFunc(out, func(l OwnLine) bool { return l.ID == "" }), nil
}

// OwnChecksText is the verdicts on tracked lines as coach check prints them.
func OwnChecksText(vs []Verdict) string {
	if len(vs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nyours: lines you wrote, never counted for or against the coach's own fixes\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tFOR\tSINCE\tWEEKS\tBEFORE\tAFTER\tOUTCOME\tREASON")
	for _, v := range vs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", v.ID, Printable(v.Title), v.sinceText(),
			v.Weeks, v.beforeText(), v.afterText(), outcomeWords(v.Outcome), v.Reason)
	}
	tw.Flush()
	for _, v := range vs {
		fmt.Fprintf(&b, "%s  %s\n", v.ID, Printable(v.Line))
	}
	return b.String()
}

// OwnLinesText is the tracked lines as coach history prints them.
func OwnLinesText(ls []OwnLine) string {
	if len(ls) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\nyours: lines you wrote, never counted for or against the coach's own fixes\n")
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tFOR\tSINCE\tLAST CHECK\tLAST OUTCOME\tLINE")
	for _, l := range ls {
		since := l.Since.Format("2006-01-02")
		if l.UntrackedAt != nil {
			since += ", untracked " + l.UntrackedAt.Format("2006-01-02")
		}
		checked := "never"
		if l.CheckedAt != nil {
			checked = l.CheckedAt.Format("2006-01-02")
		}
		o := outcomeWords(l.Outcome)
		if l.Verdict != nil && l.Verdict.measured() {
			o += ", " + l.Verdict.Reason
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", l.ID, Printable(l.For), since, checked, o, Printable(l.Line))
	}
	tw.Flush()
	return b.String()
}

func outcomeWords(o string) string {
	if o == OutcomeNotFound {
		return "not found"
	}
	return o
}
