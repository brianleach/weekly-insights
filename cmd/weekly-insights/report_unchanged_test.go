package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestReportWithoutProjectIsUnchanged: report, report --html, --trend and --out
// print what they printed before report --project was there. The golden file
// was written by the code of the commit before it, on this same home:
// go test ./cmd/weekly-insights -run TestReportWithoutProjectIsUnchanged -update
func TestReportWithoutProjectIsUnchanged(t *testing.T) {
	h := threeProjectWeeks(t)
	out := t.TempDir()
	var b strings.Builder
	for _, args := range [][]string{{}, {"--html"}, {"--trend"}, {"--trend", "--html"}, {"--current", "2026-01-10"},
		{"--previous", "2026-01-10"}, {"--html", "--out", out}} {
		b.WriteString("== report " + strings.Join(args, " ") + "\n" + h.report(args...))
	}
	for _, name := range []string{"week-2026-01-10.html", "week-2026-01-17.html", "trend.html"} {
		b.WriteString("== " + name + "\n" + readFile(t, filepath.Join(out, name)))
	}
	got := strings.ReplaceAll(strings.ReplaceAll(b.String(), out, "OUT"), h.home, "HOME")
	golden(t, "report-without-project.txt", got)
}
