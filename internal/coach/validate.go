package coach

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/brianleach/weekly-insights/internal/failures"
)

// Validator limits.
const (
	// MaxTitleRunes is the longest title any proposal may carry.
	MaxTitleRunes = 80
	// MaxClaudeMDLines is the most lines one CLAUDE.md change may add.
	MaxClaudeMDLines = 3
	// MaxDraftedLineRunes is the longest line a drafted change may hold.
	MaxDraftedLineRunes = 300
)

// gapClasses are the failure classes a drafted fix may answer.
var gapClasses = map[string]bool{
	failures.ClassHookBlocked: true,
	failures.ClassMCPError:    true,
	failures.ClassOther:       true,
}

// Validate is the one check every proposal passes, whether a rule made it or
// a model drafted it. Propose drops a proposal that fails, Draft drops a
// draft that fails, and Apply refuses one before computing any diff, so an
// edited proposals file cannot write what no rule would propose.
func Validate(p Proposal) error {
	if _, ok := weights[p.Rule]; !ok {
		return fmt.Errorf("unknown rule %q", p.Rule)
	}
	switch p.Target {
	case TargetClaudeMD, TargetSettingsAllow:
		if p.Project != "" {
			return fmt.Errorf("target %s does not take a project", p.Target)
		}
	case TargetProjectClaudeMD:
		switch {
		case p.Project == "":
			return errors.New("a project proposal names no project")
		case !filepath.IsAbs(p.Project) || filepath.Clean(p.Project) != p.Project:
			return fmt.Errorf("project %q is not an absolute, cleaned path", p.Project)
		}
	default:
		return fmt.Errorf("unknown target %q", p.Target)
	}
	if want := idOf(p); p.ID != want {
		return fmt.Errorf("ID %q does not match its rule, target and change (want %q)", p.ID, want)
	}
	switch {
	case strings.TrimSpace(p.Title) == "":
		return errors.New("title is empty")
	case strings.ContainsAny(p.Title, "\r\n"):
		return errors.New("title is more than one line")
	case utf8.RuneCountInString(p.Title) > MaxTitleRunes:
		return fmt.Errorf("title is longer than %d characters", MaxTitleRunes)
	}
	if (p.Rule == RuleDrafted) != (p.Source == SourceModel) {
		return errors.New("only a drafted (M1) proposal has source model, and it always does")
	}
	if p.Rule == RuleDrafted && p.Target != TargetClaudeMD {
		// Checked first: a drafted allow rule must never pass as an R4 one.
		return errors.New("a drafted proposal may only target CLAUDE.md")
	}
	if p.Target == TargetSettingsAllow {
		return validAllow(p.Change)
	}
	if err := validClaudeMD(p.Change); err != nil {
		return err
	}
	if p.Rule == RuleDrafted {
		return validDrafted(p)
	}
	return nil
}

// validClaudeMD checks a block for CLAUDE.md: one to three "- " lines that
// cannot open a heading, a code fence or a comment that would forge the
// managed marker. The JSON records replace a byte that is not UTF-8, and the
// block in the file would then never match its record again.
func validClaudeMD(change string) error {
	if !utf8.ValidString(change) {
		return errors.New("change is not valid UTF-8")
	}
	if fold(change) == "" {
		return errors.New("change has no words")
	}
	lines := strings.Split(strings.TrimRight(change, "\n"), "\n")
	if len(lines) > MaxClaudeMDLines {
		return fmt.Errorf("change has %d lines, more than %d", len(lines), MaxClaudeMDLines)
	}
	switch {
	case strings.Contains(change, "```"):
		return errors.New("change holds a code fence")
	case strings.Contains(change, "<!--") || strings.Contains(change, "-->"):
		return errors.New("change holds an HTML comment marker")
	}
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			return errors.New("change holds a heading")
		}
		if !strings.HasPrefix(l, "- ") {
			return fmt.Errorf("line %q does not start with \"- \"", l)
		}
		if strings.IndexFunc(l, unicode.IsControl) >= 0 {
			return errors.New("change holds a control character")
		}
	}
	return nil
}

// validAllow checks an allow rule: exactly Bash(<key>:*) for a command on
// the read-only list that carries no risky word.
func validAllow(change string) error {
	key, ok := allowKey(change)
	if !ok {
		return fmt.Errorf("allow rule %q is not of the form Bash(<command>:*)", change)
	}
	if !readOnly[key] {
		return fmt.Errorf("allow rule %q names a command that is not on the read-only list", change)
	}
	if w := riskyWord(key); w != "" {
		return fmt.Errorf("allow rule %q uses %s", change, w)
	}
	return nil
}

// validDrafted adds the drafted-only limits after the CLAUDE.md checks: shorter lines,
// no links, and a metric naming a gap a draft may answer.
func validDrafted(p Proposal) error {
	for _, l := range strings.Split(strings.TrimRight(p.Change, "\n"), "\n") {
		if utf8.RuneCountInString(l) > MaxDraftedLineRunes {
			return fmt.Errorf("a line is longer than %d characters", MaxDraftedLineRunes)
		}
	}
	lower := strings.ToLower(p.Change)
	if strings.Contains(lower, "http://") || strings.Contains(lower, "https://") {
		return errors.New("change holds a URL")
	}
	m := p.Metric
	switch {
	case m == nil:
		return errors.New("a drafted proposal has no metric")
	case m.Key == "":
		return errors.New("metric has no key")
	case m.Kind == MetricFriction && m.Class == "":
		return nil
	case m.Kind == MetricFailure && gapClasses[m.Class]:
		return nil
	}
	return fmt.Errorf("metric %q is not a known kind of gap", m.GapKey())
}
