package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// storyBackLine is the one line a story page of the bundle has that coach
// history <id> --html does not print.
const storyBackLine = "<p class=\"back\"><a href=\"coach.html\">Back to the coach page</a></p>\n"

var storyHref = regexp.MustCompile(`href="(story-[^"]*)"`)

// storyLinks is the story pages a page links to, each once, sorted.
func storyLinks(page string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range storyHref.FindAllStringSubmatch(page, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	sort.Strings(out)
	return out
}

// TestWeekStoriesDemo is the last step of a fix's whole story, end to end over
// the synthetic six-week home: week builds the bundle, the bundle holds one
// story page per fix, coach.html and trend.html link to them, and the pages
// are what coach history <id> --html prints, with the transcripts gone too.
// Run it with -v to read it as the demo.
func TestWeekStoriesDemo(t *testing.T) {
	home, root, plain := demoFixture(t)
	_, _, sentinelFake, sentinel := demoFakes(t, "")
	r1 := ""
	for _, p := range plain.Proposals {
		if p.Rule == coach.RuleCorrection {
			r1 = p.ID
		}
	}
	const applied, reverted = "3a0000000002", "4a0000000001"
	reports := filepath.Join(home, "claude-weekly-insights")

	t.Log("step 1: week builds the bundle over the six synthetic weeks")
	args := []string{"--root", root, "--days", "7", "--end", demoCurrent, "--skip-insights", "--skip-extract", "--claude", sentinelFake}
	index, err := captureStdout(t, func() error { return cmdWeek(args) })
	if err != nil {
		t.Fatalf("week: %v", err)
	}
	t.Logf("$ weekly-insights week --days 7 --end %s --skip-insights --skip-extract\n%s", demoCurrent, mask(index, home))
	bundle := filepath.Join(reports, "week-7d-"+demoCurrent)
	m := readBundle(t, bundle)

	t.Log("step 2: the bundle holds one story page per fix, applied or reverted")
	var pages []string
	for _, f := range m.Files {
		if strings.HasPrefix(f, "story-") {
			pages = append(pages, f)
		}
	}
	t.Logf("$ ls week-7d-%s | grep story\n%s", demoCurrent, strings.Join(pages, "\n"))
	want := []string{"story-" + r1 + ".html", "story-3a0000000001.html", "story-3a0000000002.html", "story-4a0000000001.html",
		"story-4a0000000002.html", "story-4a0000000003.html", "story-5a0000000001.html", "story-d00000000001.html"}
	sort.Strings(want)
	if !reflect.DeepEqual(pages, want) {
		t.Fatalf("story pages %q, want %q", pages, want)
	}
	for _, s := range m.Steps {
		if s.Name == "stories" {
			t.Logf("bundle.json stories step: %+v", s)
			if s.Status != "ok" || s.Reason != "8 fix stories, linked from coach.html and trend.html" {
				t.Errorf("stories step %+v", s)
			}
		}
	}
	if statuses(m)["stories"] == "" {
		t.Error("bundle.json has no stories step")
	}
	read := func(name string) string {
		t.Helper()
		path := filepath.Join(bundle, name)
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s is %v, want owner-only", name, fi.Mode().Perm())
		}
		return readFile(t, path)
	}
	for _, id := range []string{applied, reverted} {
		page := read("story-" + id + ".html")
		cmd, err := storyRun(id, "--html")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(page, storyBackLine) != 1 || strings.Replace(page, storyBackLine, "", 1) != cmd {
			t.Errorf("the bundle's page of %s is not coach history %s --html plus the link back:\n%s", id, id, page)
		}
		text, err := storyRun(id)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("$ sed -n '/<pre class=\"story\">/,/<\\/pre>/p' week-7d-%s/story-%s.html\n<pre class=\"story\">%s</pre>", demoCurrent, id, text)
		if got := pageText(t, page); got != text {
			t.Errorf("the page's text is not what coach history %s prints:\n%s", id, got)
		}
		if !strings.Contains(page, "<svg") {
			t.Errorf("the page of %s has no chart", id)
		}
		for _, not := range []string{"<script", "<link", "https://", "@import", "url(", "src="} {
			if strings.Contains(page, not) {
				t.Errorf("the page of %s holds %q", id, not)
			}
		}
	}
	if !strings.Contains(read("story-"+reverted+".html"), "  reverted\n") {
		t.Error("the reverted fix's page does not say reverted")
	}
	golden(t, "week-story-reverted.html", read("story-"+reverted+".html"))

	t.Log("step 3: coach.html links each fix of its table to its story, and lists the fixes with no row")
	coachPage := read("coach.html")
	var rows []string
	for _, l := range strings.Split(coachPage, "\n") {
		if strings.Contains(l, "story-") {
			rows = append(rows, l)
		}
	}
	t.Logf("$ grep story- week-7d-%s/coach.html\n%s", demoCurrent, strings.Join(rows, "\n"))
	if got := storyLinks(coachPage); !reflect.DeepEqual(got, want) {
		t.Errorf("coach.html links to %q, want every story %q", got, want)
	}
	if !strings.Contains(coachPage, `<tr><td><a href="story-`+applied+`.html">Keep commands verifiable</a> <span class="muted">`+applied+` R3</span>`) {
		t.Errorf("the applied fix's row does not link to its story:\n%s", coachPage)
	}
	_, rest, ok := strings.Cut(coachPage, "<p>"+coach.StoriesRestLabel+": ")
	rest, _, _ = strings.Cut(rest, "</p>")
	if !ok || !strings.Contains(rest, `<a href="story-`+reverted+`.html">Rethink a denied command</a> <span class="muted">`+reverted+`, reverted</span>`) {
		t.Errorf("the reverted fix is not listed under the table: %q", rest)
	}
	if strings.Contains(rest, applied) {
		t.Errorf("a fix of the table is listed under it again: %q", rest)
	}

	t.Log("step 4: trend.html links each fix annotation to the same page")
	trend := read("trend.html")
	var notes []string
	for _, l := range strings.Split(trend, "\n") {
		if strings.Contains(l, "story-") {
			notes = append(notes, l)
		}
	}
	t.Logf("$ grep story- week-7d-%s/trend.html\n%s", demoCurrent, strings.Join(notes, "\n"))
	active := []string{"story-3a0000000001.html", "story-3a0000000002.html", "story-4a0000000002.html", "story-4a0000000003.html", "story-5a0000000001.html"}
	if got := storyLinks(trend); !reflect.DeepEqual(got, active) {
		t.Errorf("trend.html links to %q, want the annotated fixes %q", got, active)
	}
	if !regexp.MustCompile(`<a href="story-` + applied + `\.html"><text [^>]*>applied: Keep commands verifiable</text></a>`).MatchString(trend) {
		t.Errorf("the applied fix's annotation is not a link:\n%s", trend)
	}
	for _, page := range []string{coachPage, trend} {
		for _, link := range storyLinks(page) {
			if _, err := os.Stat(filepath.Join(bundle, link)); err != nil {
				t.Errorf("a link names no page of the bundle: %v", err)
			}
		}
	}

	t.Log("step 5: with the transcripts directory removed the pages are the same bytes")
	kept := lstree(t, bundle)
	if err := os.RemoveAll(filepath.Join(home, ".claude", "projects")); err != nil {
		t.Fatal(err)
	}
	t.Log("$ rm -r ~/.claude/projects")
	check := func(when string) {
		t.Helper()
		built, links, left, err := weekStories(reports)
		if err != nil || left != 0 || len(links) != len(want) {
			t.Fatalf("%s: %d stories, %d left out, %v", when, len(links), left, err)
		}
		for _, f := range want {
			if string(built[f]) != read(f) {
				t.Errorf("%s: %s is no longer the bundle's page", when, f)
			}
		}
		for _, id := range []string{applied, reverted} {
			cmd, err := storyRun(id, "--html")
			if err != nil || cmd != strings.Replace(read("story-"+id+".html"), storyBackLine, "", 1) {
				t.Errorf("%s: coach history %s --html is no longer the bundle's page: %v", when, id, err)
			}
		}
	}
	check("without transcripts")
	t.Logf("$ weekly-insights coach history %s --html | diff - <(grep -v 'class=\"back\"' week-7d-%s/story-%s.html) && echo same\nsame", reverted, demoCurrent, reverted)
	// And with everything but the reports directory gone.
	if err := os.RemoveAll(filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	check("without the Claude directory")
	if lstree(t, bundle) != kept {
		t.Error("reading the stories changed the bundle")
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("the week ran claude")
	}
}

// TestWeekWithoutFixesHasNoStories: a week with no applied fix gets no story
// page, no link and no stories step.
func TestWeekWithoutFixesHasNoStories(t *testing.T) {
	args, out, _ := weekFixture(t)
	if _, err := captureStdout(t, func() error { return cmdWeek(append(args, "--skip-insights", "--skip-extract")) }); err != nil {
		t.Fatal(err)
	}
	bundle := filepath.Join(out, "week-7d-2026-01-10")
	m := readBundle(t, bundle)
	if _, ok := statuses(m)["stories"]; ok {
		t.Errorf("a stories step with no fix: %+v", m.Steps)
	}
	for _, f := range m.Files {
		if strings.HasPrefix(f, "story-") {
			t.Errorf("a story page with no fix: %s", f)
		}
		if strings.HasSuffix(f, ".html") && strings.Contains(readFile(t, filepath.Join(bundle, f)), "story-") {
			t.Errorf("%s links to a story", f)
		}
	}
}

// TestStoryFile: only an ID that is a plain name gets a page.
func TestStoryFile(t *testing.T) {
	if f, ok := storyFile("5c0000000001"); !ok || f != "story-5c0000000001.html" {
		t.Errorf("%q, %t", f, ok)
	}
	if f, ok := storyFile("Ab_9-z"); !ok || f != "story-Ab_9-z.html" {
		t.Errorf("%q, %t", f, ok)
	}
	if _, ok := storyFile(strings.Repeat("a", 64)); !ok {
		t.Error("64 characters refused")
	}
	for _, id := range []string{"", "../x", "a/b", `a\b`, "a.b", "a b", "a\x00b", `a"b`, "a<b", "é", strings.Repeat("a", 65)} {
		if f, ok := storyFile(id); ok || f != "" {
			t.Errorf("%q names the file %q", id, f)
		}
	}
}

// hostileHome is a reports directory with one fix whose every string holds
// markup, quotes and an ampersand, and one whose ID cannot name a file.
func hostileHome(t *testing.T) (reports string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	reports = filepath.Join(home, "claude-weekly-insights")
	coachDir := filepath.Join(reports, "coach")
	if err := os.MkdirAll(coachDir, 0o700); err != nil {
		t.Fatal(err)
	}
	at := func(day int) *time.Time {
		x := time.Date(2099, 1, day, 9, 0, 0, 0, time.UTC)
		return &x
	}
	rec := func(id string) coach.Record {
		return coach.Record{Action: coach.ActionApplied, ID: id, Rule: "rule " + storyHostile, Target: "/nowhere/CLAUDE.md", AppliedAt: at(12),
			Label: "label " + storyHostile, Days: 7, Title: "title " + storyHostile, Change: "- change " + storyHostile}
	}
	writeLines(t, filepath.Join(coachDir, "applied.jsonl"), []coach.Record{rec(storyFix), rec("../" + storyHostile)})
	writeLines(t, filepath.Join(coachDir, "checks.jsonl"), []coach.Verdict{{CheckedAt: *at(19), ID: storyFix, Rule: "rule " + storyHostile,
		AppliedAt: *at(12), Weeks: 1, Present: true, Before: &coach.WeekCount{Window: "before " + storyHostile, Count: 5},
		After: []coach.WeekCount{{Window: "window " + storyHostile, Count: 3}}, Outcome: "outcome " + storyHostile, Reason: "note " + storyHostile}})
	return reports
}

// storyHostile is text that would be markup if a page took it as it is, and
// storyShown is how it must stand in a page.
const (
	storyHostile = `<script>alert("x")</script> & 'q'`
	storyShown   = `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt; &amp; &#39;q&#39;`
)

// TestWeekStoriesEscape: every string a story page takes from a fix, its
// title, rule, label, the windows of its checks, an outcome and a note, shows
// as text in the page and in the chart, and so does the title on the coach
// page and on the trend annotation. A fix whose ID cannot name a file is left
// out and counted.
func TestWeekStoriesEscape(t *testing.T) {
	reports := hostileHome(t)
	pages, links, left, err := weekStories(reports)
	if err != nil {
		t.Fatal(err)
	}
	if left != 1 || len(pages) != 1 || len(links) != 1 || links[0].Href != "story-"+storyFix+".html" || links[0].Title != "title "+storyHostile {
		t.Fatalf("pages %d, links %+v, left out %d", len(pages), links, left)
	}
	page := string(pages[links[0].Href])
	text, err := storyRun(storyFix)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{"title ", "rule ", "label ", "outcome ", "note "} {
		if !strings.Contains(text, in+storyHostile) {
			t.Fatalf("the fixture's story lacks its hostile %s:\n%s", in, text)
		}
		if !strings.Contains(page, in+storyShown) {
			t.Errorf("the page does not show the %sas text", in)
		}
	}
	if pageText(t, page) != text {
		t.Errorf("the escaped text does not read back as the story:\n%s", page)
	}
	svg := page[strings.Index(page, "<svg"):strings.Index(page, "</svg>")]
	for _, want := range []string{
		`>applied, from label ` + storyShown + `</text>`,
		`<title>window ` + storyShown + `: 3</title>`,
		`: applied, from label ` + storyShown + `; window ` + storyShown + `: 3.</desc>`,
	} {
		if !strings.Contains(svg, want) {
			t.Errorf("the chart lacks %q:\n%s", want, svg)
		}
	}
	coachPage := coach.HTMLWithStories(coach.Result{}, []coach.Verdict{{ID: storyFix, Title: links[0].Title, Outcome: coach.OutcomeHolding}}, "Coach", links)
	if !strings.Contains(coachPage, `<a href="story-`+storyFix+`.html">title `+storyShown+`</a>`) {
		t.Errorf("the coach page does not link the title as text:\n%s", coachPage)
	}
	for name, got := range map[string]string{"the story page": page, "the coach page": coachPage} {
		for _, bad := range []string{"<script", `alert("x")`, " & 'q'"} {
			if strings.Contains(got, bad) {
				t.Errorf("%s holds %q as markup", name, bad)
			}
		}
	}
	// The same inputs give the same bytes.
	again, _, _, err := weekStories(reports)
	if err != nil || !reflect.DeepEqual(again, pages) {
		t.Errorf("the same files gave other pages: %v", err)
	}
}

// TestWeekStoriesUnreadable: when the records cannot be read there are no
// pages and no links, and the error is returned for the step to record.
func TestWeekStoriesUnreadable(t *testing.T) {
	reports := hostileHome(t)
	writeFile(t, filepath.Join(reports, "coach", "applied.jsonl"), "not json\n")
	pages, links, left, err := weekStories(reports)
	if err == nil || len(pages) != 0 || len(links) != 0 || left != 0 {
		t.Errorf("pages %d, links %d, left out %d, %v", len(pages), len(links), left, err)
	}
}
