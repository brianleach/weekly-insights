package coach

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// Gap thresholds. A signal is a gap when it recurs MinGapEvents times (and,
// for friction, at RateFloor per session with facets or more) and no rule
// proposal already answers it. At most MaxGaps go to the model, the most
// frequent first.
const (
	MinGapEvents = 3
	MaxGaps      = 3
	// maxDetailRunes caps one friction example sent to the model.
	maxDetailRunes = 300
	// maxGapDetails is the most friction examples sent for one gap.
	maxGapDetails = 3
)

// noGapFriction are the friction labels never drafted for: R2's three,
// which have fixed fixes, and those that are not the assistant's behavior or
// are already counted as failures.
var noGapFriction = map[string]bool{
	taxonomy.FrictionUnverifiedClaim:    true,
	taxonomy.FrictionUnsanctionedAction: true,
	taxonomy.FrictionIgnoredPreference:  true,
	taxonomy.FrictionExternalIssue:      true,
	taxonomy.FrictionUserUnclear:        true,
	taxonomy.FrictionOther:              true,
	taxonomy.FrictionToolFailed:         true,
}

// Gap is one measured signal at or above its threshold that no rule
// proposal targets.
type Gap struct {
	// Key is friction:<label> or failure:<class>:<key>, stable across runs.
	Key    string `json:"key"`
	Metric Metric `json:"metric"`
	// Count is the events in the window. Sessions is the sessions they come
	// from: for friction the sessions with facets (the rate's denominator),
	// for failures the distinct sessions that failed. Population is the
	// window's substantive sessions.
	Count      int     `json:"count"`
	Sessions   int     `json:"sessions"`
	Population int     `json:"population"`
	Rate       float64 `json:"rate,omitempty"`
	Window     string  `json:"window"`
	// Details are up to three redacted friction examples; Signature is a
	// failure group's most common normalized signature.
	Details   []string `json:"details,omitempty"`
	Signature string   `json:"signature,omitempty"`
	// Rejected are up to MaxRejectedDrafts earlier drafted fixes for this gap
	// that the user reverted or removed, or that regressed; Worked is one
	// that stuck. Both are the tool's own lines from applied.jsonl, set by
	// WithDraftHistory, redacted and truncated like Details.
	Rejected []string `json:"rejected,omitempty"`
	Worked   string   `json:"worked,omitempty"`
}

// Gaps finds what the rules measure but no rule proposal in covered answers,
// with a note when it stands down. It is deterministic: highest count first,
// ties by key, at most MaxGaps.
func Gaps(cur snapshot.Snapshot, fails []failures.Failure, covered Result) ([]Gap, []string) {
	if cur.Sessions.Substantive < MinRateSessions {
		return nil, []string{fmt.Sprintf("draft stood down: window %s has %d substantive sessions, fewer than %d",
			cur.Window.Label, cur.Sessions.Substantive, MinRateSessions)}
	}
	done := coveredKeys(covered)
	var out []Gap
	withFacets := max(cur.Sessions.WithFacets, 1)
	for _, label := range sortedKeys(cur.Friction) {
		n := cur.Friction[label]
		rate := float64(n) / float64(withFacets)
		m := Metric{Kind: MetricFriction, Key: label}
		if noGapFriction[label] || n < MinGapEvents || rate < RateFloor || done[m.GapKey()] {
			continue
		}
		out = append(out, Gap{
			Key: m.GapKey(), Metric: m, Count: n, Sessions: cur.Sessions.WithFacets,
			Population: cur.Sessions.Substantive, Rate: rate, Window: cur.Window.Label,
			Details: frictionDetails(cur.FrictionDetails, label),
		})
	}
	for _, g := range failureGaps(fails) {
		if g.count < MinGapEvents {
			continue
		}
		class, key, _ := strings.Cut(g.key, "\x00")
		m := Metric{Kind: MetricFailure, Class: class, Key: key}
		if done[m.GapKey()] {
			continue
		}
		out = append(out, Gap{
			Key: m.GapKey(), Metric: m, Count: g.count, Sessions: len(g.sessions),
			Population: cur.Sessions.Substantive, Window: cur.Window.Label, Signature: topSignature(g.items),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Key < out[j].Key
	})
	if len(out) > MaxGaps {
		out = out[:MaxGaps]
	}
	return out, nil
}

// coveredKeys are the gap keys a proposal in r already answers, by its
// metric. R2's labels never gap, so its proposals need no entry here.
func coveredKeys(r Result) map[string]bool {
	out := map[string]bool{}
	for _, p := range append(append([]Proposal{}, r.Proposals...), r.Suppressed...) {
		if p.Metric != nil {
			out[p.Metric.GapKey()] = true
		}
	}
	return out
}

// failureGaps groups the failure classes no rule reads: hooks by base name,
// MCP errors by server, the residue by signature.
func failureGaps(fs []failures.Failure) []failureGroup {
	return groupFailures(fs, func(f failures.Failure) string {
		k := gapFailureKey(f)
		if k == "" {
			return ""
		}
		return f.Class + "\x00" + k
	})
}

// gapFailureKey is a failure's group key within its class, the Key of a
// failure gap's Metric, or "" for a class no gap reads.
func gapFailureKey(f failures.Failure) string {
	switch f.Class {
	case failures.ClassHookBlocked:
		if d := strings.TrimRight(f.Detail, "/"); d != "" {
			return path.Base(d)
		}
	case failures.ClassMCPError:
		return f.Detail
	case failures.ClassOther:
		return f.Signature
	}
	return ""
}

// topSignature is the most common signature among items, ties by text.
func topSignature(items []failures.Failure) string {
	n := map[string]int{}
	for _, f := range items {
		if f.Signature != "" {
			n[f.Signature]++
		}
	}
	best := ""
	for _, s := range sortedKeys(n) {
		if best == "" || n[s] > n[best] {
			best = s
		}
	}
	return best
}

// frictionDetails picks up to maxGapDetails of the window's friction
// examples for a label, redacted and truncated, the ones sharing the most
// words with the label first. Details carry no label, so this is a best
// guess; session, date and project are never kept.
func frictionDetails(ds []snapshot.FrictionDetail, label string) []string {
	words := strings.Fields(strings.ReplaceAll(label, "_", " "))
	type cand struct {
		score int
		d     snapshot.FrictionDetail
		text  string
	}
	var cs []cand
	seen := map[string]bool{}
	for _, d := range ds {
		text := truncateRunes(failures.Redact(d.Detail), maxDetailRunes)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		f, score := " "+fold(text)+" ", 0
		for _, w := range words {
			if strings.Contains(f, " "+w) {
				score++
			}
		}
		cs = append(cs, cand{score, d, text})
	}
	sort.Slice(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.score != b.score {
			return a.score > b.score
		}
		if a.d.Date != b.d.Date {
			return a.d.Date < b.d.Date
		}
		return a.text < b.text
	})
	var out []string
	for _, c := range cs {
		if len(out) == maxGapDetails {
			break
		}
		out = append(out, c.text)
	}
	return out
}
