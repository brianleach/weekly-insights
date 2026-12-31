package coach

import (
	"strings"
	"testing"
)

// TestHTMLWithStoriesLinks: a fix in the table links from its name to its
// story, a fix with no story has no link, and a fix with a story and no row
// is listed under the table. Without stories the page is HTMLWith's.
func TestHTMLWithStoriesLinks(t *testing.T) {
	vs := []Verdict{{ID: "5c0000000001", Rule: RuleHarness, Title: "Read before editing", Outcome: OutcomeHolding},
		{ID: "5c0000000002", Rule: RuleHarness, Title: "No story yet", Outcome: OutcomeNotYet}}
	plain := HTMLWith(Result{}, vs, "Coach")
	if strings.Contains(plain, "<a href") || strings.Contains(plain, StoriesRestLabel) {
		t.Fatalf("a page without stories links to one:\n%s", plain)
	}
	if got := HTMLWithStories(Result{}, vs, "Coach", nil); got != plain {
		t.Error("no stories must give HTMLWith's page")
	}
	stories := []StoryLink{{ID: "5c0000000001", Title: "Read before editing", State: "applied, holding", Href: "story-5c0000000001.html"},
		{ID: "4a0000000001", Title: "Rethink a denied command", State: "reverted", Href: "story-4a0000000001.html"}}
	got := HTMLWithStories(Result{}, vs, "Coach", stories)
	for name, want := range map[string]string{
		"the row's link":        `<tr><td><a href="story-5c0000000001.html">Read before editing</a> <span class="muted">5c0000000001 R3</span>`,
		"the row with no story": `<tr><td>No story yet <span class="muted">5c0000000002 R3</span>`,
		"the fix with no row": `</table></div>
<p>` + StoriesRestLabel + `: <a href="story-4a0000000001.html">Rethink a denied command</a> <span class="muted">4a0000000001, reverted</span></p>
<h2>Proposals</h2>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s: want %q in:\n%s", name, want, got)
		}
	}
	if n := strings.Count(got, "<a href"); n != 2 {
		t.Errorf("%d links, want one per story", n)
	}
	// With the two links taken out the page is the plain one.
	bare := strings.Replace(got, `<a href="story-5c0000000001.html">Read before editing</a>`, "Read before editing", 1)
	_, rest, _ := strings.Cut(bare, "<p>"+StoriesRestLabel)
	line, _, _ := strings.Cut(rest, "</p>\n")
	if strings.Replace(bare, "<p>"+StoriesRestLabel+line+"</p>\n", "", 1) != plain {
		t.Error("the stories changed more than the links")
	}
}

// TestHTMLWithStoriesNoVerdicts: with nothing checked, a reverted fix's story
// can still be reached, and an untitled fix goes by its ID.
func TestHTMLWithStoriesNoVerdicts(t *testing.T) {
	got := HTMLWithStories(Result{}, nil, "Coach", []StoryLink{{ID: "4a0000000001", State: "reverted", Href: "story-4a0000000001.html"},
		{ID: "4a0000000002", Title: "Second", State: "reverted", Href: "story-4a0000000002.html"}})
	want := `<h2>Applied fixes</h2><p>` + StoriesRestLabel + `: <a href="story-4a0000000001.html">4a0000000001</a> <span class="muted">4a0000000001, reverted</span>; ` +
		`<a href="story-4a0000000002.html">Second</a> <span class="muted">4a0000000002, reverted</span></p>
<h2>Proposals</h2>`
	if !strings.Contains(got, want) {
		t.Errorf("want %q in:\n%s", want, got)
	}
	if strings.Contains(got, "<table") {
		t.Errorf("a table with no verdicts:\n%s", got)
	}
}

// TestHTMLWithStoriesEscapes: a title, an ID, a state and a link that hold
// markup, quotes and an ampersand are text and attribute values.
func TestHTMLWithStoriesEscapes(t *testing.T) {
	const hostile, shown = `<script>alert("x")</script> & 'q'`, `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt; &amp; &#39;q&#39;`
	vs := []Verdict{{ID: "id " + hostile, Rule: RuleHarness, Title: "title " + hostile, Outcome: OutcomeHolding}}
	got := HTMLWithStories(Result{}, vs, "Coach", []StoryLink{
		{ID: "id " + hostile, Title: "title " + hostile, State: "applied", Href: "row " + hostile},
		{ID: "gone " + hostile, Title: "old " + hostile, State: "state " + hostile, Href: "rest " + hostile}})
	for _, bad := range []string{"<script", `alert("x")`, " & 'q'"} {
		if strings.Contains(got, bad) {
			t.Fatalf("the page holds %q as markup:\n%s", bad, got)
		}
	}
	for _, want := range []string{
		`<a href="row ` + shown + `">title ` + shown + `</a>`,
		`<a href="rest ` + shown + `">old ` + shown + `</a> <span class="muted">gone ` + shown + `, state ` + shown + `</span>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in:\n%s", want, got)
		}
	}
}
