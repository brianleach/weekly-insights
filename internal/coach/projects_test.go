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
		if err := appendRecord(dir, appliedFile, r); err != nil {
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
	page := ProjectsHTML(ProjectsPage{Title: "Week <1>", Checked: in, NotRanked: "no <reason>"})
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
	if a, b := table(ProjectsHTML(ProjectsPage{Title: "t", Checked: one})), table(HTMLWith(Result{}, one[0].Verdicts, "t")); a != b {
		t.Errorf("tables differ:\n%s\n%s", a, b)
	}
}

// TestProjectsHTMLSections places every directory once: its own fixes and
// those of a directory inside it with the project, and any other after.
func TestProjectsHTMLSections(t *testing.T) {
	at := time.Date(2026, 1, 11, 9, 0, 0, 0, time.UTC)
	v := func(outcome, reason string) []Verdict {
		return []Verdict{{ID: "9d41e07c2b3a", Rule: RuleHarness, Title: "Read first", AppliedAt: at, Outcome: outcome, Reason: reason}}
	}
	top := &Proposal{ID: "aaaaaaaaaaaa", Rule: RuleShell, Title: "Check <paths> & 'more'", Status: StatusNew, Change: "- a < b & 'c'"}
	page := ProjectsHTML(ProjectsPage{Title: "t", MinRanked: 3, Flags: " --days 7", Outside: "1 session: /home/<x> (1)",
		Projects: []ProjectRow{
			{Project: "/w/z\x1b", Found: true, Ranked: true, Sessions: 4, Failures: 1, Avoidable: 1, AvoidablePerSession: 0.25, Proposals: 3, Top: top},
			{Project: "/w/app", Found: true, Ranked: true, Sessions: 3, Error: "open <it>"},
			{Project: "/w/few", Found: true, Sessions: 1},
			{Project: "/w/gone", Sessions: 1},
		},
		Checked: []ProjectSection{
			{Dir: "/w/app", Verdicts: v(OutcomeStuck, "own")},
			{Dir: "/w/app-other", Verdicts: v(OutcomeStuck, "sibling")},
			{Dir: "/w/app/web", Verdicts: v(OutcomeRemoved, "nested & 'so'")},
			{Dir: "/w/late", Verdicts: v(OutcomeRegressed, "late")},
		}})
	last := -1
	for _, want := range []string{
		`<h2>/w/z\033</h2>`, "<b>0.25 avoidable failures per session</b> &middot; 4 sessions &middot; 1 failed call, 1 avoidable",
		"Check &lt;paths&gt; &amp; &#39;more&#39;", "<pre>- a &lt; b &amp; &#39;c&#39;</pre>", "2 more to propose",
		"<pre>weekly-insights coach --project &#34;$(printf &#39;/w/z\\033&#39;)&#34; --days 7</pre>",
		"<h2>/w/app</h2>", "could not be read: open &lt;it&gt;", "<h3>Applied fixes</h3>", "own", "<p>In /w/app/web:</p>", "nested &amp; &#39;so&#39;",
		"<pre>weekly-insights coach --project &#39;/w/app/web&#39; --days 7</pre>", "<pre>weekly-insights coach --project &#39;/w/app&#39; --days 7</pre>",
		"Too few sessions read to rank (fewer than 3)", "<h2>/w/few</h2>", "nothing new to propose",
		"<h2>/w/gone</h2>", "directory not found, nothing proposed",
		"Fixes applied in other directories", "<h2>/w/late</h2>", "<h2>/w/app-other</h2>", "sibling",
		"Sessions in no project", "1 session: /home/&lt;x&gt; (1)",
	} {
		i := strings.Index(page, strings.ReplaceAll(want, `\\`, `\`))
		if i <= last {
			t.Errorf("%q at %d, want it after %d in\n%s", want, i, last, page)
		}
		last = i
	}
	// The gone project and those with no sessions get no command.
	if n := strings.Count(page, "weekly-insights coach --project"); n != 4 {
		t.Errorf("%d commands, want 4", n)
	}
	if n := strings.Count(page, "/w/app/web:"); n != 1 {
		t.Errorf("%d sections for the subdirectory", n)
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
			"/work/a\nb", "/work/a\x03\x1b[201~\nid; 'q' $HOME %d \\n", "/work/a\xff!b", "/work/!!\x01 !id", "/work/\u202egnp", "/work/a\x017",
		} {
			q := ShellQuote(dir)
			if strings.ContainsFunc(q, func(r rune) bool { return r < ' ' || r == 0x7f }) {
				t.Errorf("a control character is left in %q", q)
			}
			// An interactive shell would expand it inside the double quotes.
			if strings.HasPrefix(q, `"`) && strings.Contains(q, "!") {
				t.Errorf("a history character is left in %q", q)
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

// TestNewTrend compares only the last two windows, never an older one, and
// calls a window that is not 7 days a window.
func TestNewTrend(t *testing.T) {
	w := func(sessions, read, avoidable int) TrendWindow {
		return TrendWindow{Sessions: sessions, SessionsRead: read, Avoidable: avoidable}
	}
	for _, c := range []struct {
		windows []TrendWindow
		days    int
		change  string
		text    string
	}{
		{[]TrendWindow{w(3, 3, 9), w(3, 3, 3), w(3, 3, 6)}, 7, ChangeHigher, "2.00 avoidable per session, higher (3.00, 1.00 the weeks before)"},
		{[]TrendWindow{w(3, 3, 9), w(3, 3, 3), w(3, 3, 6)}, 14, ChangeHigher, "2.00 avoidable per session, higher (3.00, 1.00 the windows before)"},
		{[]TrendWindow{w(3, 3, 9), w(7, 2, 0), w(3, 3, 6)}, 7, "", "2.00 avoidable per session, not compared: transcripts missing for 5 of 7 sessions last week (3.00, - from 7 sessions the weeks before)"},
		{[]TrendWindow{w(3, 3, 9), w(1, 0, 0), w(3, 3, 6)}, 30, "", "2.00 avoidable per session, not compared: 1 session in the window before (3.00, - from 1 session the windows before)"},
		{[]TrendWindow{w(3, 3, 9), w(1, 1, 0), w(4, 2, 6)}, 30, "", "- avoidable per session, not compared: transcripts missing for 2 of 4 sessions in this window (3.00, - from 1 session the windows before)"},
	} {
		tr := NewTrend(c.windows, 3, c.days)
		change := ""
		if tr.Change != nil {
			change = *tr.Change
		}
		cur := tr.Windows[2]
		r := ProjectRow{Ranked: cur.AvoidablePerSession != nil, AvoidablePerSession: 2, Trend: tr}
		if change != c.change || (tr.ChangeReason == "") != (change != "") || r.RateText() != c.text {
			t.Errorf("%+v: %q, reason %q, %q, want %q", c.windows, change, tr.ChangeReason, r.RateText(), c.text)
		}
	}
}
