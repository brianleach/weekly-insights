package coach

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const demoProject = "/work/demo-app"

func hasNote(r Result, want string) bool {
	for _, n := range r.Notes {
		if strings.Contains(n, want) {
			return true
		}
	}
	return false
}

// TestProjectRetargetsWithOwnIDs retargets every CLAUDE.md proposal to the
// project's CLAUDE.md under an ID that names the project, while the global
// run keeps the old IDs.
func TestProjectRetargetsWithOwnIDs(t *testing.T) {
	global := Propose(fixture())
	in := fixture()
	in.Project = demoProject
	proj := Propose(in)
	other := fixture()
	other.Project = "/work/other-app"
	two := Propose(other)
	if proj.Project != demoProject || global.Project != "" {
		t.Errorf("result project %q, global %q", proj.Project, global.Project)
	}
	if len(proj.Proposals) != len(global.Proposals) || len(proj.Proposals) != 3 {
		t.Fatalf("global %v, project %v", rulesOf(global), rulesOf(proj))
	}
	for i, g := range global.Proposals {
		if g.Target != TargetClaudeMD || g.Project != "" || g.ID != proposalID(g.Rule, g.Target, g.Change) {
			t.Errorf("global proposal changed: %+v", g)
		}
		p := proj.Proposals[i]
		if p.Target != TargetProjectClaudeMD || p.Project != demoProject {
			t.Errorf("not retargeted: %+v", p)
		}
		if p.ID == g.ID || p.ID == two.Proposals[i].ID {
			t.Errorf("%s: project ID %s collides (global %s, other project %s)", p.Rule, p.ID, g.ID, two.Proposals[i].ID)
		}
		if err := Validate(p); err != nil {
			t.Errorf("%s: %v", p.Rule, err)
		}
	}
	if !strings.Contains(TextAll(proj, "h", false), "target:   project_claude_md (/work/demo-app/CLAUDE.md)") {
		t.Errorf("text has no project target line:\n%s", TextAll(proj, "h", false))
	}
}

// TestProjectDropsAllowRules drops an R4 allow rule with one note and keeps
// R4's CLAUDE.md note, retargeted.
func TestProjectDropsAllowRules(t *testing.T) {
	fs := append(append(denied(3, "git status"), denied(3, "rm -rf build")...), denied(3, "git log")...)
	in := Input{Current: snap("2026-01-10", 12), Failures: fs}
	global := Propose(in)
	allows := 0
	for _, p := range global.Proposals {
		if p.Target == TargetSettingsAllow {
			allows++
		}
	}
	if allows != 2 {
		t.Fatalf("fixture should give two allow rules globally: %v", rulesOf(global))
	}
	in.Project = demoProject
	proj := Propose(in)
	if len(proj.Proposals) != 1 {
		t.Fatalf("project proposals %v", rulesOf(proj))
	}
	p := proj.Proposals[0]
	if p.Rule != RuleDenied || p.Target != TargetProjectClaudeMD || p.Project != demoProject || !strings.Contains(p.Change, "rm") {
		t.Errorf("kept %+v", p)
	}
	n := 0
	for _, note := range proj.Notes {
		if note == projectAllowNote {
			n++
		}
	}
	if n != 1 {
		t.Errorf("allow note %d times: %v", n, proj.Notes)
	}
	if hasNote(global, projectAllowNote) {
		t.Errorf("global run carries the project note")
	}
}

// TestProjectR2StandDownNamesProjectWindow names the project window.
func TestProjectR2StandDownNamesProjectWindow(t *testing.T) {
	cur, prev := rateWindows(5, 0.2, 0.3, 0.4)
	r := Propose(Input{Current: cur, Previous: prev, Project: demoProject})
	want := "R2 stood down: project window 2025-12-27 under " + demoProject + " has 5 substantive sessions, fewer than 10"
	if !hasNote(r, want) {
		t.Errorf("notes %v", r.Notes)
	}
	g := Propose(Input{Current: cur, Previous: prev})
	if !hasNote(g, "R2 stood down: window 2025-12-27 has 5") || hasNote(g, "project window") {
		t.Errorf("global notes %v", g.Notes)
	}
}

// TestProjectRefusesDrafts keeps model drafts out of project scope.
func TestProjectRefusesDrafts(t *testing.T) {
	in := Input{Current: snap("2026-01-10", 12), Drafted: []Proposal{drafted("- Confirm the approach before a large change.")},
		Project: demoProject}
	r := Propose(in)
	if len(r.Proposals) != 0 || !hasNote(r, "a drafted proposal may only target CLAUDE.md") {
		t.Errorf("draft kept: %v, notes %v", rulesOf(r), r.Notes)
	}
}

// TestProjectAlreadyPresent reads the text it is given, as for the global
// file: the caller passes the project's CLAUDE.md followed by the global one.
func TestProjectAlreadyPresent(t *testing.T) {
	in := fixture()
	in.Project = demoProject
	in.ClaudeMD = "- Do not wait with sleep loops or chained sleeps. Run long commands in the background and check on them.\n"
	r := Propose(in)
	last := r.Proposals[len(r.Proposals)-1]
	if last.Rule != RuleHarness || last.Status != StatusAlreadyPresent || last.Target != TargetProjectClaudeMD {
		t.Errorf("last %+v", last)
	}
}

func projectProposal() Proposal {
	p := Proposal{Rule: RuleHarness, Title: "Read before editing", Target: TargetProjectClaudeMD, Project: demoProject,
		Change: "- Read a file before editing or overwriting it.", Risk: "low"}
	p.ID = idOf(p)
	return p
}

func TestValidateProject(t *testing.T) {
	if err := Validate(projectProposal()); err != nil {
		t.Fatalf("valid project proposal refused: %v", err)
	}
	reID := func(p Proposal) Proposal { p.ID = idOf(p); return p }
	noProject := projectProposal()
	noProject.Project = ""
	relative := projectProposal()
	relative.Project = "work/demo-app"
	unclean := projectProposal()
	unclean.Project = "/work/demo-app/"
	onGlobal := projectProposal()
	onGlobal.Target = TargetClaudeMD
	onAllow := Proposal{Rule: RuleDenied, Title: "Allow", Target: TargetSettingsAllow, Change: "Bash(ls:*)", Project: demoProject}
	wrongID := projectProposal()
	wrongID.ID = proposalID(wrongID.Rule, wrongID.Target, wrongID.Change)
	m1 := drafted("- Confirm the approach before a large change.")
	m1.Target, m1.Project = TargetProjectClaudeMD, demoProject
	bad := projectProposal()
	bad.Change = "# heading"
	for name, c := range map[string]struct {
		p    Proposal
		want string
	}{
		"no project":     {reID(noProject), "names no project"},
		"relative":       {reID(relative), "not an absolute, cleaned path"},
		"unclean":        {reID(unclean), "not an absolute, cleaned path"},
		"project global": {reID(onGlobal), "does not take a project"},
		"project allow":  {reID(onAllow), "does not take a project"},
		"wrong id":       {wrongID, "does not match"},
		"m1":             {reID(m1), "a drafted proposal may only target CLAUDE.md"},
		"claude md rule": {reID(bad), "heading"},
	} {
		err := Validate(c.p)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", name, err, c.want)
		}
	}
}

// TestApplyRefusesProjectProposals writes nothing for a project proposal.
func TestApplyRefusesProjectProposals(t *testing.T) {
	claude, reports := t.TempDir(), t.TempDir()
	md := filepath.Join(claude, "CLAUDE.md")
	if err := os.WriteFile(md, []byte("# Mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Apply([]Proposal{projectProposal()}, Options{ClaudeDir: claude, ReportsDir: reports, Write: true})
	if err == nil || err.Error() != projectProposal().ID+": project proposals need --project "+demoProject || len(out) != 0 {
		t.Fatalf("out %v, err %v", out, err)
	}
	if b, _ := os.ReadFile(md); string(b) != "# Mine\n" {
		t.Errorf("CLAUDE.md changed: %q", b)
	}
	if left := tree(t, reports); len(left) != 1 {
		t.Errorf("reports dir written: %v", left)
	}
}
