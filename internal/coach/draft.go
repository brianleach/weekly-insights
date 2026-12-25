package coach

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/prompt"
	"github.com/brianleach/weekly-insights/internal/runner"
	"github.com/brianleach/weekly-insights/internal/safeio"
)

// Drafting limits.
const (
	// DefaultDraftTimeout bounds the one drafting call.
	DefaultDraftTimeout = 3 * time.Minute
	// MaxDraftInputBytes caps what goes to the model on stdin; the lowest
	// ranked gaps are dropped until it fits.
	MaxDraftInputBytes = 16 * 1024
	// DraftRisk is the risk every drafted proposal carries.
	DraftRisk = "medium: model-drafted, review the wording"
)

// DraftOptions is how Draft calls the user's own Claude Code.
type DraftOptions struct {
	ClaudeBin string
	// Token is the resolved OAuth token; empty leaves the child to its own
	// login.
	Token   string
	Timeout time.Duration
	Stderr  io.Writer
	// ReplyPath, when set, keeps the raw reply there (0600) so a rejected
	// draft can be inspected.
	ReplyPath string
}

// DraftInput is exactly what Draft sends on stdin for gaps, the gaps that
// fit under MaxDraftInputBytes, and a note per gap dropped to fit. Only the
// fields written here leave the machine.
func DraftInput(gaps []Gap) (string, []Gap, []string) {
	kept := append([]Gap(nil), gaps...)
	var notes []string
	for {
		var b strings.Builder
		for i, g := range kept {
			if i > 0 {
				b.WriteByte('\n')
			}
			writeGap(&b, g)
		}
		if b.Len() <= MaxDraftInputBytes || len(kept) == 0 {
			return b.String(), kept, notes
		}
		last := kept[len(kept)-1]
		notes = append(notes, fmt.Sprintf("draft input over %d bytes: gap %s not sent", MaxDraftInputBytes, last.Key))
		kept = kept[:len(kept)-1]
	}
}

func writeGap(b *strings.Builder, g Gap) {
	fmt.Fprintf(b, "Gap: %s\n", g.Key)
	if g.Metric.Kind == MetricFriction {
		fmt.Fprintf(b, "Kind: friction\nLabel: %s\n", g.Metric.Key)
	} else {
		fmt.Fprintf(b, "Kind: failure\nClass: %s\nKey: %s\n", g.Metric.Class, g.Metric.Key)
	}
	fmt.Fprintf(b, "Events: %d\nSessions: %d\nSubstantive sessions: %d\nWindow: %s\n",
		g.Count, g.Sessions, g.Population, g.Window)
	for _, d := range g.Details {
		fmt.Fprintf(b, "Example: %s\n", d)
	}
	if g.Signature != "" {
		fmt.Fprintf(b, "Signature: %s\n", g.Signature)
	}
	for _, r := range g.Rejected {
		fmt.Fprintf(b, "%s: %s\n", RejectedDraftLabel, r)
	}
	if g.Worked != "" {
		fmt.Fprintf(b, "%s: %s\n", WorkedDraftLabel, g.Worked)
	}
}

// What the draft input says beside earlier drafts for the same gap.
const (
	RejectedDraftLabel = "Rejected earlier draft (the user rejected these; do not repeat them)"
	WorkedDraftLabel   = "Earlier draft that stuck (this worked before)"
	// MaxRejectedDrafts is the most rejected earlier drafts sent per gap.
	MaxRejectedDrafts = 3
)

// WithDraftHistory readies gaps for drafting from what earlier drafts did.
// A gap whose kind (M1:<gap key>) the kind rule suppresses is left out with
// a note. Every other gap carries up to MaxRejectedDrafts earlier drafted
// change texts for its kind whose latest episode ended reverted, removed or
// regressed, and one whose latest episode stuck, newest first. The texts are
// read from the apply records only, so no other CLAUDE.md text is sent, the
// words of a rewording included.
func WithDraftHistory(gaps []Gap, recs []Record, h History) ([]Gap, []string) {
	change := map[string]string{}
	for _, r := range recs {
		if r.Action == ActionApplied && r.Rule == RuleDrafted && r.Change != "" {
			change[r.ID] = r.Change
		}
	}
	var out []Gap
	var notes []string
	for _, g := range gaps {
		kind := RuleDrafted + ":" + g.Key
		if k, ok := h.ByKind(kind); ok && kindSuppressed(tally(k)) {
			t := tally(k)
			notes = append(notes, fmt.Sprintf("drafts for %s were rejected %d of %d times; not drafting it again; `coach history` shows them",
				g.Key, t.rejections(), t.Decided))
			continue
		}
		type earlier struct {
			at      time.Time
			id      string
			outcome string
		}
		var es []earlier
		for _, f := range h.Fixes {
			if f.Kind != kind || len(f.Episodes) == 0 || change[f.ID] == "" {
				continue
			}
			// The words of a rewording are the user's: neither they nor what
			// became of them says anything about the draft.
			last := len(f.Episodes) - 1
			for last > 0 && f.Episodes[last].Reworded {
				last--
			}
			e := f.Episodes[last]
			es = append(es, earlier{e.AppliedAt, f.ID, e.Outcome})
		}
		sort.Slice(es, func(i, j int) bool {
			if !es[i].at.Equal(es[j].at) {
				return es[i].at.After(es[j].at)
			}
			return es[i].id < es[j].id
		})
		g.Rejected, g.Worked = nil, ""
		seen := map[string]bool{}
		for _, e := range es {
			text := truncateRunes(failures.Redact(oneLine(change[e.id])), maxDetailRunes)
			if text == "" || seen[text] {
				continue
			}
			switch e.outcome {
			case OutcomeReverted, OutcomeRemoved, OutcomeRegressed:
				if len(g.Rejected) < MaxRejectedDrafts {
					g.Rejected = append(g.Rejected, text)
					seen[text] = true
				}
			case OutcomeStuck:
				if g.Worked == "" {
					g.Worked = text
					seen[text] = true
				}
			}
		}
		out = append(out, g)
	}
	return out, notes
}

// DraftsNotStuck is the line coach --draft prints before drafting when model
// drafts as a whole have at least SuppressKindDecided decided fixes and none
// stuck, and whether it applies.
func DraftsNotStuck(h History) (string, bool) {
	d := h.Drafted
	if d.Decided < SuppressKindDecided || d.Stuck > 0 {
		return "", false
	}
	return fmt.Sprintf("model-drafted fixes have not stuck yet (0 of %d); drafting anyway because --draft was given", d.Decided), true
}

// draftReply is the shape the prompt asks for. Target is read only so a
// reply that names one can be refused.
type draftReply struct {
	Proposals []struct {
		Gap    string `json:"gap"`
		Title  string `json:"title"`
		Change string `json:"change"`
		Target string `json:"target"`
	} `json:"proposals"`
}

// Draft asks the user's own `claude -p` for one CLAUDE.md fix per gap, in a
// single call built like extract's, and keeps only drafts that pass
// Validate. Everything but the title and change text is set here. A reply
// that cannot be used is a note; an error means the call itself failed.
func Draft(ctx context.Context, gaps []Gap, o DraftOptions) ([]Proposal, []string, error) {
	input, kept, notes := DraftInput(gaps)
	if len(kept) == 0 {
		return nil, notes, nil
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = DefaultDraftTimeout
	}
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Instructions as the prompt, data on stdin, as extract does.
	cmd := exec.CommandContext(dctx, o.ClaudeBin, "-p", prompt.CoachDraft(), "--output-format", "text")
	cmd.Dir = os.TempDir()
	env := runner.BaseEnv()
	// BaseEnv strips any inherited token, so it is put back only when resolved.
	if o.Token != "" {
		env = append(env, "CLAUDE_CODE_OAUTH_TOKEN="+o.Token)
	}
	cmd.Env = env
	cmd.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = o.Stderr
	// A killed child can leave a grandchild holding stdout open.
	cmd.WaitDelay = 2 * time.Second
	runErr := cmd.Run()

	if ctx.Err() != nil {
		return nil, notes, ctx.Err()
	}
	if strings.Contains(out.String(), "Not logged in") {
		return nil, notes, runner.ErrNotLoggedIn
	}
	if dctx.Err() != nil {
		return nil, notes, fmt.Errorf("draft timed out after %s", timeout)
	}
	if runErr != nil {
		return nil, notes, fmt.Errorf("running %s -p: %v", o.ClaudeBin, runErr)
	}
	if o.ReplyPath != "" {
		if err := safeio.WriteFile(o.ReplyPath, out.Bytes(), 0o600); err != nil {
			return nil, notes, err
		}
	}
	ps, more := parseDrafts(out.String(), kept)
	return ps, append(notes, more...), nil
}

var reDraftObject = regexp.MustCompile(`(?s)\{.*\}`)

// parseDrafts turns a reply into validated proposals, one per known gap, and
// a note for everything dropped.
func parseDrafts(reply string, gaps []Gap) ([]Proposal, []string) {
	raw := reDraftObject.FindString(reply)
	var r draftReply
	if raw == "" || json.Unmarshal([]byte(raw), &r) != nil {
		return nil, []string{"draft reply held no JSON object; nothing drafted"}
	}
	byKey := map[string]Gap{}
	for _, g := range gaps {
		byKey[g.Key] = g
	}
	var out []Proposal
	var notes []string
	done := map[string]bool{}
	for _, d := range r.Proposals {
		g, ok := byKey[d.Gap]
		switch {
		case !ok:
			notes = append(notes, fmt.Sprintf("draft for unknown gap %q dropped", d.Gap))
			continue
		case done[d.Gap]:
			notes = append(notes, fmt.Sprintf("second draft for gap %s dropped", d.Gap))
			continue
		case d.Target != "" && d.Target != TargetClaudeMD:
			notes = append(notes, fmt.Sprintf("draft for gap %s dropped: a drafted proposal may only target CLAUDE.md", d.Gap))
			continue
		}
		done[d.Gap] = true
		p := draftProposal(g, strings.TrimSpace(d.Title), strings.TrimSpace(strings.ReplaceAll(d.Change, "\r\n", "\n")))
		if err := Validate(p); err != nil {
			notes = append(notes, fmt.Sprintf("draft for gap %s dropped: %v", d.Gap, err))
			continue
		}
		out = append(out, p)
	}
	return out, notes
}

// draftProposal builds a drafted proposal: only title and change come from
// the model.
func draftProposal(g Gap, title, change string) Proposal {
	m := g.Metric
	p := Proposal{
		Rule: RuleDrafted, Title: title, Target: TargetClaudeMD, Change: change,
		Risk: DraftRisk, Source: SourceModel, Metric: &m,
		Evidence: Evidence{
			Count: g.Count, Sessions: g.Sessions, Population: g.Population,
			Weeks: []WeekCount{{Window: g.Window, Count: g.Count, Rate: g.Rate}},
		},
	}
	p.ID = proposalID(p.Rule, p.Target, p.Change)
	return p
}
