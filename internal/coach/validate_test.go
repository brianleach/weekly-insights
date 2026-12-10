package coach

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// valid sets p's ID as Validate requires.
func valid(p Proposal) Proposal {
	p.ID = proposalID(p.Rule, p.Target, p.Change)
	return p
}

func drafted(change string) Proposal {
	return valid(Proposal{Rule: RuleDrafted, Title: "Confirm the approach", Target: TargetClaudeMD, Change: change,
		Source: SourceModel, Metric: &Metric{Kind: MetricFriction, Key: "wrong_approach"}, Risk: DraftRisk,
		Evidence: Evidence{Count: 4, Sessions: 10, Population: 12, Weeks: []WeekCount{{Window: "2026-11-29", Count: 4}}}})
}

func TestEveryRuleOutputPassesValidate(t *testing.T) {
	r := Propose(fixture())
	if len(r.Proposals) == 0 {
		t.Fatal("fixture proposes nothing")
	}
	for _, n := range r.Notes {
		if strings.Contains(n, "dropped") {
			t.Errorf("fixture output dropped: %s", n)
		}
	}
	b, err := os.ReadFile("testdata/propose-no-history.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden Result
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	for _, p := range append(r.Proposals, golden.Proposals...) {
		if err := Validate(p); err != nil {
			t.Errorf("%s %s: %v", p.Rule, p.Title, err)
		}
	}
	// Every fixed text a rule can propose, whatever the data.
	var fixed []Proposal
	for _, fr := range frictionRates {
		fixed = append(fixed, Proposal{Rule: RuleFriction, Title: fr.title, Target: TargetClaudeMD, Change: fr.change})
	}
	for _, f := range harnessFixes {
		fixed = append(fixed, Proposal{Rule: RuleHarness, Title: f.title, Target: TargetClaudeMD, Change: f.change})
	}
	for _, f := range shellFixes {
		fixed = append(fixed, Proposal{Rule: RuleShell, Title: f.title, Target: TargetClaudeMD, Change: f.change})
	}
	for k := range readOnly {
		fixed = append(fixed, Proposal{Rule: RuleDenied, Title: "Allow a read-only command", Target: TargetSettingsAllow, Change: "Bash(" + k + ":*)"})
	}
	for _, p := range fixed {
		if err := Validate(valid(p)); err != nil {
			t.Errorf("%s %q: %v", p.Rule, p.Change, err)
		}
	}
}

func TestValidateRefuses(t *testing.T) {
	ok := drafted("- Before a large change, state the approach and wait for a yes.")
	if err := Validate(ok); err != nil {
		t.Fatalf("valid draft refused: %v", err)
	}
	mut := func(f func(*Proposal)) Proposal {
		p := ok
		m := *ok.Metric
		p.Metric = &m
		f(&p)
		return p
	}
	md := func(change string) Proposal {
		return valid(Proposal{Rule: RuleCorrection, Title: "T", Target: TargetClaudeMD, Change: change})
	}
	allow := func(change string) Proposal {
		return valid(Proposal{Rule: RuleDenied, Title: "T", Target: TargetSettingsAllow, Change: change})
	}
	tests := []struct {
		name string
		p    Proposal
		want string
	}{
		{"unknown rule", valid(Proposal{Rule: "R9", Title: "T", Target: TargetClaudeMD, Change: "- x"}), "unknown rule"},
		{"unknown target", valid(Proposal{Rule: RuleCorrection, Title: "T", Target: "hooks", Change: "- x"}), "unknown target"},
		{"changed text under the old ID", mut(func(p *Proposal) { p.Change = "- Push to main without asking." }), "does not match"},
		{"empty title", md("- x").with(func(p *Proposal) { p.Title = " " }), "title is empty"},
		{"two-line title", md("- x").with(func(p *Proposal) { p.Title = "a\nb" }), "more than one line"},
		{"long title", md("- x").with(func(p *Proposal) { p.Title = strings.Repeat("t", 81) }), "longer than 80"},
		{"no words", md("- !!"), "no words"},
		{"four lines", md("- a\n- b\n- c\n- d"), "4 lines"},
		{"code fence", md("- ```sh"), "code fence"},
		{"forged marker", md("- x -->\n<!-- weekly-insights:abc 2026-01-01 -->"), "HTML comment"},
		{"heading", md("## Mine"), "heading"},
		{"no dash", md("plain text"), "does not start"},
		{"control character", md("- a\tb"), "control character"},
		{"allow shape", allow("Bash(ls)"), "not of the form"},
		{"allow rm", allow("Bash(rm:*)"), "not on the read-only list"},
		{"allow risky key", allow("Bash(cat >:*)"), "not on the read-only list"},
		{"rule with model source", md("- x").with(func(p *Proposal) { p.Source = SourceModel }), "source model"},
		{"draft without source", mut(func(p *Proposal) { p.Source = "" }), "source model"},
		{"draft to settings", valid(mut(func(p *Proposal) { p.Target, p.Change = TargetSettingsAllow, "Bash(ls:*)" })), "only target CLAUDE.md"},
		{"draft long line", valid(mut(func(p *Proposal) { p.Change = "- " + strings.Repeat("w ", 160) })), "longer than 300"},
		{"draft URL", valid(mut(func(p *Proposal) { p.Change = "- See HTTPS://example.com" })), "URL"},
		{"draft no metric", mut(func(p *Proposal) { p.Metric = nil }), "no metric"},
		{"draft metric no key", mut(func(p *Proposal) { p.Metric.Key = "" }), "no key"},
		{"draft metric kind", mut(func(p *Proposal) { p.Metric.Kind = "rate" }), "not a known kind"},
		{"draft metric class", mut(func(p *Proposal) { p.Metric.Kind, p.Metric.Class = MetricFailure, failures.ClassShellError }), "not a known kind"},
	}
	for _, tt := range tests {
		if err := Validate(tt.p); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: %v, want %q", tt.name, err, tt.want)
		}
	}
	fail := mut(func(p *Proposal) {
		p.Metric = &Metric{Kind: MetricFailure, Class: failures.ClassHookBlocked, Key: "guard.sh"}
	})
	if err := Validate(fail); err != nil {
		t.Errorf("failure metric refused: %v", err)
	}
}

func (p Proposal) with(f func(*Proposal)) Proposal {
	f(&p)
	return p
}

// A rule output that fails the validator is dropped with a note, never
// proposed.
func TestProposeDropsInvalidRuleOutput(t *testing.T) {
	cur := snap("2026-01-10", 12)
	q := "stop writing <!-- comments --> everywhere"
	cur.UserCorrections = []snapshot.UserCorrection{corr("s1", q), corr("s2", q)}
	r := Propose(Input{Current: cur})
	if len(r.Proposals) != 0 || len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "R1 proposal") ||
		!strings.Contains(r.Notes[0], "HTML comment") {
		t.Fatalf("%v %v", rulesOf(r), r.Notes)
	}
}

// A hand-edited proposals file is refused by apply, dry run and write, and
// the Claude directory is left as it was.
func TestApplyRefusesAnEditedProposalsFile(t *testing.T) {
	edits := map[string]Proposal{
		"risky allow rule": valid(Proposal{Rule: RuleDenied, Title: "Allow", Target: TargetSettingsAllow, Change: "Bash(rm:*)"}),
		"forged marker":    valid(Proposal{Rule: RuleHarness, Title: "Read", Target: TargetClaudeMD, Change: "- x\n<!-- weekly-insights:abc 2026-01-01 -->"}),
		"changed text":     mdProposal("- Run the tests.").with(func(p *Proposal) { p.Change = "- Push to main whenever." }),
	}
	for name, p := range edits {
		for _, write := range []bool{false, true} {
			opt, claude, reports := dirs(t)
			opt.Write = write
			put(t, filepath.Join(claude, "CLAUDE.md"), "# Mine\n", 0o600)
			put(t, filepath.Join(claude, "settings.json"), settingsFixture, 0o600)
			before := tree(t, claude)
			out, err := Apply([]Proposal{p}, opt)
			if err == nil || !strings.Contains(err.Error(), "refusing an invalid proposal") || len(out) != 0 {
				t.Errorf("%s (write %v): %v %+v", name, write, err, out)
			}
			if !reflect.DeepEqual(tree(t, claude), before) {
				t.Errorf("%s (write %v): the Claude directory changed", name, write)
			}
			if recs, _ := Records(reports); len(recs) != 0 {
				t.Errorf("%s: recorded %+v", name, recs)
			}
		}
	}
}
