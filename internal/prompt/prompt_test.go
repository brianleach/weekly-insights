package prompt

import (
	"strings"
	"testing"
)

func TestCoachDraftPromptNamesTheReplyShape(t *testing.T) {
	p := CoachDraft()
	for _, want := range []string{`{"proposals":[{"gap":"<the gap key from its Gap: line>","title":"...","change":"- ..."}]}`,
		"One to three lines", "No headings, no code fences"} {
		if !strings.Contains(p, want) {
			t.Errorf("drafting prompt lacks %q", want)
		}
	}
	if strings.Contains(p, "\u2014") || p == Extraction() {
		t.Error("drafting prompt has an em dash or is the extraction prompt")
	}
}
