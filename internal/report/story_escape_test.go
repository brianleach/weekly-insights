package report

import (
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// hostile is text a fix could carry in its title, a label or a note, and
// shown is how it must stand in a page: as text.
const (
	hostile = `<script>alert("x")</script> & 'q'`
	shown   = `&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt; &amp; &#39;q&#39;`
)

// raw says which of the marks of markup the hostile text would make are in
// got.
func raw(got string) []string {
	var found []string
	for _, bad := range []string{"<script", `alert("x")`, "</script>", " & 'q'"} {
		if strings.Contains(got, bad) {
			found = append(found, bad)
		}
	}
	return found
}

// TestStoryChartEscapesLabels: a slot label and a mark label that hold
// markup, quotes and an ampersand are text in the chart, in the axis, in the
// mark's own label, in a point's title and in the text alternative.
func TestStoryChartEscapesLabels(t *testing.T) {
	slots := []string{"first " + hostile, "second " + hostile}
	got := StoryChart(slots, []StoryPoint{{}, {Value: 2, OK: true}}, []StoryMark{{Slot: 0, Label: "mark " + hostile}})
	if bad := raw(got); len(bad) > 0 {
		t.Fatalf("the chart holds %q as markup:\n%s", bad, got)
	}
	for name, want := range map[string]string{
		"the mark's label":     `stroke-width:3">mark ` + shown + `</text>`,
		"the point's title":    `<title>second ` + shown + `: 2</title>`,
		"the text alternative": `<desc>first ` + shown + `: mark ` + shown + `; second ` + shown + `: 2.</desc>`,
		"the axis":             `>first ` + shown + `</text>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is not there as text, want %q in:\n%s", name, want, got)
		}
	}
}

// TestStoryHTMLEscapesEveryString: every string the page takes, the ID, the
// project, the story text and the link back, is text or an attribute value
// and never markup.
func TestStoryHTMLEscapesEveryString(t *testing.T) {
	p := StoryPage{ID: "id " + hostile, Project: "dir " + hostile, Text: "text " + hostile + "\n",
		Slots: []string{"slot " + hostile}, Points: []StoryPoint{{Value: 1, OK: true}}, Marks: []StoryMark{{Slot: 0, Label: "mark " + hostile}},
		BackHref: `back.html"><script>alert("x")</script>`, BackText: "back " + hostile}
	got := StoryHTML(p)
	if bad := raw(got); len(bad) > 0 {
		t.Fatalf("the page holds %q as markup:\n%s", bad, got)
	}
	for name, want := range map[string]string{
		"the ID":          `fix <code>id ` + shown + `</code>`,
		"the project":     `<code class="project-path">dir ` + shown + `</code>`,
		"the story text":  `<pre class="story">text ` + shown + "\n</pre>",
		"the mark":        `>mark ` + shown + `</text>`,
		"the slot":        `>slot ` + shown + `</text>`,
		"the back link":   `<a href="back.html&#34;&gt;&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;">back ` + shown + `</a>`,
		"the point title": `<title>slot ` + shown + `: 1</title>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s is not there as text, want %q in:\n%s", name, want, got)
		}
	}
}

// TestStoryHTMLBackLink: a page with no link back is the page as it was, and
// the link is one line of its own.
func TestStoryHTMLBackLink(t *testing.T) {
	slots, points, marks := storySlots()
	p := StoryPage{ID: "5c0000000001", Text: "one line\n", Slots: slots, Points: points, Marks: marks}
	alone := StoryHTML(p)
	if strings.Contains(alone, `class="back"`) {
		t.Fatalf("a page that stands alone links back:\n%s", alone)
	}
	p.BackHref, p.BackText = "coach.html", "Back to the coach page"
	const line = "<p class=\"back\"><a href=\"coach.html\">Back to the coach page</a></p>\n"
	with := StoryHTML(p)
	if strings.Count(with, line) != 1 || strings.Replace(with, line, "", 1) != alone {
		t.Errorf("the link back changed more than its own line:\n%s", with)
	}
}

// TestTrendAnnotationLinks: an annotation with an Href is a link around its
// label on its own chart, escaped, and one without is the label as before.
func TestTrendAnnotationLinks(t *testing.T) {
	a := snapshot.Snapshot{Window: snapshot.Window{Label: "2099-01-04", Days: 7, Start: "2098-12-29T00:00:00Z", End: "2099-01-04T23:59:59Z"},
		Sessions: snapshot.Sessions{Substantive: 4}, Rates: map[string]float64{snapshot.RateFrictionPerSession: 1}}
	b := a
	b.Window = snapshot.Window{Label: "2099-01-11", Days: 7, Start: "2099-01-05T00:00:00Z", End: "2099-01-11T23:59:59Z"}
	snaps := []snapshot.Snapshot{a, b}
	plain := TrendHTMLWith(snaps, []Annotation{{Week: "2099-01-11", Label: "applied: " + hostile, Metric: "sessions"}})
	linked := TrendHTMLWith(snaps, []Annotation{{Week: "2099-01-11", Label: "applied: " + hostile, Metric: "sessions",
		Href: `story-5c0000000001.html"><script>alert("x")</script>`}})
	if bad := raw(linked); len(bad) > 0 {
		t.Fatalf("the trend page holds %q as markup:\n%s", bad, linked)
	}
	if strings.Contains(plain, "<a href") || strings.Contains(plain, "text-decoration:underline") {
		t.Errorf("an annotation without an Href is a link:\n%s", plain)
	}
	want := `<a href="story-5c0000000001.html&#34;&gt;&lt;script&gt;alert(&#34;x&#34;)&lt;/script&gt;"><text `
	if strings.Count(linked, want) != 1 {
		t.Fatalf("want one link, on the chart of the annotation's metric:\n%s", linked)
	}
	if !strings.Contains(linked, `;text-decoration:underline">applied: `+shown+`</text></a>`) {
		t.Errorf("the link does not hold the label as text:\n%s", linked)
	}
	// Without its link the page is the plain one.
	unlinked := strings.Replace(strings.Replace(linked, want, "<text ", 1), "</text></a>", "</text>", 1)
	if strings.Replace(unlinked, ";text-decoration:underline", "", 1) != plain {
		t.Error("the link changed more than the label it stands around")
	}
}
