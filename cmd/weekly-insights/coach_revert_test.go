package main

import (
	"path/filepath"
	"strings"
	"testing"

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
