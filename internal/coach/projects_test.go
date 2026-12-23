package coach

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAppliedProjects(t *testing.T) {
	dir := t.TempDir()
	if got, err := AppliedProjects(dir); err != nil || got != nil {
		t.Fatalf("no applied.jsonl: %v, %v", got, err)
	}
	at := time.Date(2026, 1, 11, 9, 0, 0, 0, time.UTC)
	for _, r := range []Record{
		{Action: ActionApplied, ID: "global", AppliedAt: &at},
		{Action: ActionApplied, ID: "one", AppliedAt: &at, Project: "/work/zeta"},
		{Action: ActionApplied, ID: "one", AppliedAt: &at, Project: "/work/alpha"},
		{Action: ActionApplied, ID: "two", AppliedAt: &at, Project: "/work/alpha"},
		{Action: ActionReverted, ID: "two", RevertedAt: &at, Project: "/work/alpha"},
		{Action: ActionApplied, ID: "one", AppliedAt: &at, Project: "/work/undone"},
		{Action: ActionReverted, ID: "one", RevertedAt: &at, Project: "/work/undone"},
	} {
		if err := appendRecord(dir, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := AppliedProjects(dir)
	if want := []string{"/work/alpha", "/work/zeta"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("projects %v, %v, want %v", got, err, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "coach", "applied.jsonl"), []byte("{broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := AppliedProjects(dir); err == nil {
		t.Errorf("a broken applied.jsonl gave %v and no error", got)
	}
}

func TestProjectsHTML(t *testing.T) {
	at := time.Date(2026, 1, 11, 9, 0, 0, 0, time.UTC)
	v := func(outcome, reason string) []Verdict {
		return []Verdict{{ID: "9d41e07c2b3a", Rule: RuleHarness, Title: "Read <first>", AppliedAt: at, Outcome: outcome, Reason: reason}}
	}
	in := []ProjectSection{
		{Dir: "/work/c", NotJudged: "directory not found, not judged"},
		{Dir: "/work/d", NotJudged: "check failed: <i>"},
		{Dir: "/work/b", Verdicts: v(OutcomeStuck, "6 to 0")},
		{Dir: "/work/z", Verdicts: v(OutcomeRemoved, "a <b> reason")},
		{Dir: "/work/<b>it's", Verdicts: v(OutcomeRegressed, "6 to 15")},
	}
	page := ProjectsHTML(in, "Week <1>")
	if in[0].Dir != "/work/c" {
		t.Error("the caller's slice was reordered")
	}
	last := -1
	for _, want := range []string{"<h1>Week &lt;1&gt;</h1>", "<h2>/work/&lt;b&gt;it&#39;s</h2>", "<h2>/work/z</h2>", "<h2>/work/b</h2>",
		"<h2>/work/c</h2>\n<p class=\"muted\">directory not found, not judged</p>"} {
		i := strings.Index(page, want)
		if i <= last {
			t.Errorf("%q at %d, want it after %d", want, i, last)
		}
		last = i
	}
	for _, want := range []string{
		`<pre>weekly-insights coach --project &#39;/work/&lt;b&gt;it&#39;\&#39;&#39;s&#39;</pre>`,
		`<pre>weekly-insights coach --project &#39;/work/z&#39;</pre>`,
		"a &lt;b&gt; reason", "check failed: &lt;i&gt;", "Read &lt;first&gt;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q in\n%s", want, page)
		}
	}
	if n := strings.Count(page, "weekly-insights coach --project"); n != 2 {
		t.Errorf("%d commands, want one for each regressed or removed project", n)
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "http") {
		t.Error("the page has a script or an external asset")
	}

	// applied.jsonl can be edited by hand, its IDs and rules included.
	odd := []Verdict{{ID: "<i>", Rule: "<u>", AppliedAt: at, Outcome: OutcomeStuck}}
	if p := HTMLWith(Result{}, odd, "t"); strings.Contains(p, "<i>") || strings.Contains(p, "<u>") {
		t.Errorf("an ID or rule is not escaped:\n%s", p)
	}

	// The table is the one coach.html has.
	table := func(s string) string {
		a, b := strings.Index(s, "<table>"), strings.Index(s, "</table>")
		if a < 0 || b < 0 {
			t.Fatalf("no table in\n%s", s)
		}
		return s[a:b]
	}
	one := in[2:3]
	if a, b := table(ProjectsHTML(one, "t")), table(HTMLWith(Result{}, one[0].Verdicts, "t")); a != b {
		t.Errorf("tables differ:\n%s\n%s", a, b)
	}
}

// TestShellQuote runs the quoted word in real shells: each must read back
// exactly the directory, and nothing in it may reach the terminal raw.
func TestShellQuote(t *testing.T) {
	ran := 0
	for _, sh := range []string{"sh", "dash", "bash", "zsh"} {
		bin, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		ran++
		for _, dir := range []string{
			"/work/app", "/work/it's", "/work/$(touch x)`id`", `/work/a\b "q" %s *`, "/work/caf\u00e9",
			"/work/a\nb", "/work/a\x03\x1b[201~\nid; 'q' $HOME %d \\n", "/work/\u202egnp", "/work/a\x017",
		} {
			q := shellQuote(dir)
			if strings.ContainsFunc(q, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				t.Errorf("a control character is left in %q", q)
			}
			out, err := exec.Command(bin, "-c", `printf '%s|' `+q).Output()
			if err != nil || string(out) != dir+"|" {
				t.Errorf("%s read %s as %q, %v, want %q", sh, q, out, err, dir)
			}
		}
	}
	if ran == 0 {
		t.Skip("no shell on PATH")
	}
}
