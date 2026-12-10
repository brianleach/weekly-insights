// Package prompt embeds the model prompts in the binary: facet extraction and
// the coach's drafting prompt.
//
// The prompt is the contract between this tool and whatever model extracts
// facets. Shipping it inside the binary means a single distributed artifact
// carries the vocabulary it expects, so a stale copy on disk cannot silently
// produce labels the aggregator will not recognize.
package prompt

import _ "embed"

//go:embed extraction.md
var extraction string

// Extraction returns the facet-extraction prompt.
func Extraction() string { return extraction }

//go:embed coach_draft.md
var coachDraft string

// CoachDraft returns the prompt coach --draft sends with the uncovered gaps.
func CoachDraft() string { return coachDraft }
