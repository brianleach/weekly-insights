package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
	"github.com/brianleach/weekly-insights/internal/store"
)

// TestCoachRevertOneOfSeveral takes the older of two fixes back out of a file
// that changed since, and the commands that read the records see an ordinary
// revert: history counts it, check judges the fix left, and it applies again.
func TestCoachRevertOneOfSeveral(t *testing.T) {
	h := newProjectHome(t)
	h.add(h.project, baseWeek, nil, editBeforeRead, missingPath)
	h.week(h.project, afterWeek, 10, 0)
	h.aggregate("2026-01-10", "2026-01-24")
	first := h.applyRule(coach.RuleShell, projectApplied)
	second := h.applyRule(coach.RuleHarness, projectApplied)
	md := filepath.Join(h.claude, "CLAUDE.md")
	writeFile(t, md, "added by hand\n"+readFile(t, md))

	before := lstree(t, h.home)
	const only = "takes out this fix only; the rest of the file stays\n"
	out, err := h.apply("revert", first)
	if err != nil || !strings.Contains(out, only) || !strings.Contains(out, "dry run: nothing was written") || strings.Contains(out, "backup: ") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if lstree(t, h.home) != before {
		t.Fatal("a dry run changed the home")
	}
	out, err = h.apply("revert", first, "--write")
	if err != nil || !strings.Contains(out, only) || !strings.Contains(out, "backup: ") || !strings.Contains(out, "written, sha256 ") {
		t.Fatalf("write: %v\n%s", err, out)
	}
	if got := readFile(t, md); strings.Contains(got, first) || !strings.Contains(got, second) || !strings.HasPrefix(got, "added by hand\n# Mine\n") {
		t.Fatalf("CLAUDE.md:\n%s", got)
	}

	vs, err := runCoachCheck(h.paths(), store.Config{}, h.reports(), h.claude, projectNow)
	if err != nil || len(vs) != 1 || vs[0].ID != second || !vs[0].Present {
		t.Fatalf("check %+v, %v", vs, err)
	}
	hist, err := loadHistory(h.reports())
	if err != nil {
		t.Fatal(err)
	}
	reverted := 0
	for _, f := range hist.Fixes {
		reverted += f.Outcomes[coach.OutcomeReverted]
	}
	if reverted != 1 {
		t.Fatalf("history counts %d reverted: %+v", reverted, hist)
	}

	if out, err = h.apply("apply", first, "--write"); err != nil || !strings.Contains(readFile(t, md), first) {
		t.Fatalf("apply again: %v\n%s", err, out)
	}

	// The fix is now as apply left the file, so its backup is restored whole.
	out, err = h.apply("revert", first)
	if err != nil || strings.Contains(out, only) {
		t.Fatalf("unchanged file: %v\n%s", err, out)
	}
}

// TestReapplyIsWhatApplyAdds: the same fix is applied globally and in a project,
// the global one is reworded and the project's block deleted. The project is
// offered the words that apply then writes.
func TestReapplyIsWhatApplyAdds(t *testing.T) {
	h := newProjectHome(t)
	h.week(h.project, baseWeek, 10, 2)
	h.aggregate("2026-01-10")
	global := h.applyRule(coach.RuleHarness, projectApplied)
	id, target := h.applyProjectAt()
	if _, err := coach.Reword(global, "- Open a file with Read first.", coach.Options{ClaudeDir: h.claude, ReportsDir: h.reports(),
		Write: true, Now: projectApplied.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, target, "# Demo app\n")
	if _, err := h.checkCmd("--project", h.project); err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{nil, {"--no-learn"}} {
		out, err := captureStdout(t, func() error { return cmdCoach(h.args(append(flags, "--project", h.project)...)) })
		if err != nil || !strings.Contains(out, "reapply_suggested") || strings.Contains(out, "Open a file with Read first") || strings.Contains(out, "reworded") {
			t.Errorf("%v: %v\n%s", flags, err, out)
		}
	}
	ps := byRule(h.coach("--project", h.project), coach.RuleHarness)
	if len(ps) != 1 || ps[0].ID != id || ps[0].Words != "" || ps[0].RewordedAt != nil {
		t.Fatalf("%+v", ps)
	}
	if out, err := h.apply("apply", id, "--project", h.project, "--write"); err != nil || !strings.Contains(readFile(t, target), ps[0].Change) {
		t.Errorf("apply: %v\n%s", err, out)
	}
}
