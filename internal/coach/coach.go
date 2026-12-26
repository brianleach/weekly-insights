// Package coach turns what the tool measures into ranked, concrete changes to
// the user's Claude Code setup.
//
// Every rule here is a pure function over data the tool already has: the
// current snapshot, the snapshots before it, the window's classified failures,
// the global CLAUDE.md and the settings allow list. No rule calls a model, so
// the same inputs give the same proposals, in the same order, with the same
// IDs, which is what lets a later run check whether a proposal was applied and
// whether it stuck.
//
// Propose only proposes. Apply (apply.go) writes to the Claude config
// directory, and only when its caller asks for a write.
package coach

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
)

// Targets: the file a proposal would change.
const (
	// TargetClaudeMD is the global CLAUDE.md in the Claude config directory.
	TargetClaudeMD = "claude_md"
	// TargetSettingsAllow is permissions.allow in the global settings.json.
	TargetSettingsAllow = "settings_allow"
	// TargetProjectClaudeMD is the CLAUDE.md at the root of one project,
	// named by Proposal.Project.
	TargetProjectClaudeMD = "project_claude_md"
)

// Statuses. Applied is reserved for the apply step.
const (
	StatusNew            = "new"
	StatusAlreadyPresent = "already_present"
	StatusApplied        = "applied"
)

// Rule names.
const (
	RuleCorrection = "R1"
	RuleFriction   = "R2"
	RuleHarness    = "R3"
	RuleDenied     = "R4"
	RuleShell      = "R5"
	// RuleDrafted is a CLAUDE.md fix drafted by the user's own Claude Code
	// for a gap no rule covers (draft.go). It is the one rule whose text
	// comes from a model, and only coach --draft produces it.
	RuleDrafted = "M1"
)

// SourceModel marks a proposal whose text a model drafted.
const SourceModel = "model"

// weights scale a rule's recurrence count into a score. A correction the user
// typed themselves outranks a counted pattern of the same size, because it is
// the most direct evidence of what they want.
var weights = map[string]int{
	RuleCorrection: 3,
	RuleFriction:   2,
	RuleHarness:    2,
	RuleDenied:     1,
	RuleShell:      1,
	RuleDrafted:    1,
}

// Proposal is one concrete change and the evidence behind it.
type Proposal struct {
	// ID is a hash of rule, target and normalized change, so the same finding
	// next week carries the same ID.
	ID     string `json:"id"`
	Rule   string `json:"rule"`
	Title  string `json:"title"`
	Target string `json:"target"`
	// Project is the project directory a TargetProjectClaudeMD proposal is
	// for, absolute and cleaned. It is empty for every other target.
	Project string `json:"project,omitempty"`
	// Change is the exact block to append to CLAUDE.md, or the exact allow
	// rule string.
	Change   string   `json:"change"`
	Evidence Evidence `json:"evidence"`
	Score    int      `json:"score"`
	Risk     string   `json:"risk"`
	Status   string   `json:"status"`
	// Verdict is the latest check of this fix when it regressed or was
	// removed, the evidence for StatusReapplySuggested.
	Verdict *Verdict `json:"verdict,omitempty"`
	// Next is the commands for a fix of StatusReapplySuggested that is still in
	// its file, where applying it again does nothing, or for an edited one.
	Next []string `json:"next,omitempty"`
	// Words is what the file says now for a fix reworded at RewordedAt. Change
	// stays the text the rule proposes, which the ID is made from.
	Words      string     `json:"words,omitempty"`
	RewordedAt *time.Time `json:"reworded_at,omitempty"`
	// Edited says Words were written by hand and not accepted yet. Next is
	// then the command that accepts them.
	Edited bool `json:"edited,omitempty"`
	// Learning is how the history moved the score, set only when the input
	// carries a History.
	Learning *Learning `json:"learning,omitempty"`
	// Source is SourceModel for a drafted proposal, empty for a rule's.
	Source string `json:"source,omitempty"`
	// Metric is the gap a drafted proposal answers; drafted text changes
	// week to week, so learning and measurement follow the gap.
	Metric *Metric `json:"metric,omitempty"`
}

// Metric kinds.
const (
	MetricFriction = "friction"
	MetricFailure  = "failure"
)

// Metric names one measured signal: a friction label (Key), or a failure
// class (Class) and its group key (Key).
type Metric struct {
	Kind  string `json:"kind"`
	Class string `json:"class,omitempty"`
	Key   string `json:"key"`
}

// GapKey is the metric written as a gap key: friction:<label> or
// failure:<class>:<key>.
func (m Metric) GapKey() string {
	if m.Kind == MetricFriction {
		return MetricFriction + ":" + m.Key
	}
	return m.Kind + ":" + m.Class + ":" + m.Key
}

// Evidence is what a proposal rests on.
type Evidence struct {
	// Count is the recurrence the score is built from.
	Count int `json:"count"`
	// Sessions is how many sessions the finding was seen in, and Population
	// the substantive sessions of the current window, so a reader can judge
	// the sample.
	Sessions   int         `json:"sessions"`
	Population int         `json:"population"`
	Weeks      []WeekCount `json:"weeks"`
	SessionIDs []string    `json:"session_ids,omitempty"`
	Quotes     []string    `json:"quotes,omitempty"`
}

// WeekCount is one window's measurement. Rate is set for rate rules.
type WeekCount struct {
	Window string  `json:"window"`
	Count  int     `json:"count"`
	Rate   float64 `json:"rate,omitempty"`
}

// Input is everything the rules read.
type Input struct {
	Current snapshot.Snapshot
	// Previous may hold any snapshots in any order; only those of the same
	// window length that end before Current are used.
	Previous []snapshot.Snapshot
	Failures []failures.Failure
	// FrictionSessions is the short IDs of the current window's sessions behind
	// each friction label (snapshot.FrictionSessions). It only names sessions
	// in the evidence and never moves an ID, a score or the order.
	FrictionSessions map[string][]string
	ClaudeMD         string
	Allow            []string
	// Verdicts is the latest did-it-stick verdict per proposal ID. A stuck
	// fix is not proposed again; a regressed or removed one is marked
	// StatusReapplySuggested.
	Verdicts map[string]Verdict
	// InPlace is the applied fixes still in the files, by ID.
	InPlace map[string]Record
	// History is the track record of applied fixes (BuildHistory). Nil means
	// no learning: the score is the base score and nothing is suppressed.
	History *History
	// Drafted are model-drafted proposals (Draft) to rank with the rules'
	// output. Each passes the same validator.
	Drafted []Proposal
	// Project, when set, scopes the run to one project directory: CLAUDE.md
	// proposals target that project's CLAUDE.md and allow rules are dropped,
	// since they live in the global settings.json.
	Project string
}

// Result is the ranked proposals plus the reasons any rule stood down.
type Result struct {
	Proposals []Proposal `json:"proposals"`
	Notes     []string   `json:"notes,omitempty"`
	// Suppressed are proposals the history stands down, ranked the same way.
	// They are still applyable by ID.
	Suppressed []Proposal `json:"suppressed,omitempty"`
	// Project is the project directory of a project run, empty otherwise.
	Project string `json:"project,omitempty"`
}

// rule is one pure rule. It returns its proposals and any notes.
type rule func(cur snapshot.Snapshot, prev []snapshot.Snapshot, fs []failures.Failure) ([]Proposal, []string)

var rules = []rule{ruleCorrections, ruleFriction, ruleHarness, ruleDenied, ruleShell}

// Propose runs every rule and returns the ranked result.
func Propose(in Input) Result {
	prev := earlier(in.Current, in.Previous)
	res := Result{Proposals: []Proposal{}, Project: in.Project}
	for _, r := range rules {
		ps, notes := r(in.Current, prev, in.Failures)
		res.Proposals = append(res.Proposals, ps...)
		res.Notes = append(res.Notes, notes...)
	}
	res.Proposals = append(res.Proposals, in.Drafted...)
	if in.Project != "" {
		res.Proposals, res.Notes = toProject(in.Project, res.Proposals, res.Notes)
	}
	allow := map[string]bool{}
	for _, a := range in.Allow {
		allow[strings.TrimSpace(a)] = true
	}
	claudeMD := fold(in.ClaudeMD)
	kept := res.Proposals[:0]
	var suppressed []Proposal
	for _, p := range res.Proposals {
		p.ID = idOf(p)
		if err := Validate(p); err != nil {
			res.Notes = append(res.Notes, fmt.Sprintf("%s proposal %q dropped: %v", p.Rule, p.Title, err))
			continue
		}
		nameSessions(&p, in)
		p.Score = p.Evidence.Count * weights[p.Rule]
		p.Status = StatusNew
		standing, inPlace := in.InPlace[p.ID]
		if r, ok := rewordedFrom(p, in.InPlace); ok && r.edited != "" {
			p.Status, p.Words, p.Edited, p.Next = StatusAlreadyPresent, r.edited, true, []string{r.acceptCommand()}
		} else if ok {
			p.Status, p.Words, p.RewordedAt = StatusAlreadyPresent, r.Change, r.RewordedAt
		} else if present(&p, claudeMD, allow) {
			p.Status = StatusAlreadyPresent
		}
		reapply := false
		// A verdict on the words before an edit by hand says nothing about it.
		if v, ok := in.Verdicts[p.ID]; ok && !p.Edited {
			switch v.Outcome {
			case OutcomeStuck:
				continue
			case OutcomeRegressed, OutcomeRemoved:
				reapply = true
				if inPlace {
					p.Next = nextCommands(standing)
				}
				if in.History == nil {
					p.Status, p.Verdict = StatusReapplySuggested, &v
				}
			}
		}
		if in.History != nil {
			l, sup := learn(in.History, p.ID, KindOf(p.Rule, p.Target, p.Metric), p.Score)
			p.Learning = &l
			p.Score = l.Base * l.FactorPct / 100
			if sup {
				// Suppression beats reapply_suggested: an ID the user
				// rejected twice is not suggested again.
				suppressed = append(suppressed, p)
				continue
			}
			if reapply {
				v := in.Verdicts[p.ID]
				p.Status, p.Verdict = StatusReapplySuggested, &v
			}
		}
		if reapply && !inPlace {
			// Another fix has these words. Applying this one adds its first ones.
			p.Words, p.RewordedAt = "", nil
		}
		kept = append(kept, p)
	}
	res.Proposals = kept
	rank(res.Proposals)
	if len(suppressed) > 0 {
		rank(suppressed)
		res.Suppressed = suppressed
	}
	return res
}

// nameSessions puts the sessions behind a friction rate or a drafted fix in its
// evidence, which their rule or gap does not name. A gap is what a draft sends
// to the model, so the IDs are added to the proposal only.
func nameSessions(p *Proposal, in Input) {
	if label, _ := FrictionLabel(*p); label != "" {
		p.Evidence.SessionIDs = in.FrictionSessions[label]
		return
	}
	match, err := failureMatch(RuleDrafted, p.Change, p.Metric)
	if err != nil {
		// Not drafted for a failure: the rule named its own sessions.
		return
	}
	sessions := map[string]bool{}
	for _, f := range in.Failures {
		if match(f) {
			sessions[f.Session] = true
		}
	}
	p.Evidence.SessionIDs = sortedKeys(sessions)
}

// earlier keeps the snapshots of the current window length that end before
// it, oldest first, so input order never changes the result.
func earlier(cur snapshot.Snapshot, all []snapshot.Snapshot) []snapshot.Snapshot {
	var out []snapshot.Snapshot
	for _, s := range all {
		if s.Window.Days == cur.Window.Days && s.Window.Label < cur.Window.Label {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Window.Label < out[j].Window.Label })
	return out
}

func present(p *Proposal, claudeMD string, allow map[string]bool) bool {
	if p.Target == TargetSettingsAllow {
		return allow[p.Change]
	}
	f := fold(p.Change)
	return f != "" && strings.Contains(claudeMD, f)
}

// rank orders new and reapply suggested proposals that are not demoted
// first, then demoted ones, then already present, each group by score, then
// by ID, so the order is total and deterministic. Without history nothing is
// demoted.
func rank(ps []Proposal) {
	sort.Slice(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if ga, gb := group(a), group(b); ga != gb {
			return ga < gb
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.ID < b.ID
	})
}

// group is a proposal's rank group: 0 to propose, 1 demoted, 2 already
// present.
func group(p Proposal) int {
	switch {
	case p.Status == StatusAlreadyPresent:
		return 2
	case p.Learning != nil && p.Learning.State == StateDemoted:
		return 1
	}
	return 0
}

// projectAllowNote is the one note a project run leaves for the allow rules
// it drops.
const projectAllowNote = "R4 allow rules stay in the global settings.json; run coach without --project for them"

// toProject retargets every CLAUDE.md proposal to the project's CLAUDE.md and
// drops every allow rule with one note. A drafted proposal is retargeted too,
// so the validator refuses it: drafts stay global. R2's stand-down note names
// the project window it read.
func toProject(project string, ps []Proposal, notes []string) ([]Proposal, []string) {
	out := ps[:0]
	dropped := false
	for _, p := range ps {
		switch p.Target {
		case TargetSettingsAllow:
			dropped = true
			continue
		case TargetClaudeMD:
			p.Target, p.Project = TargetProjectClaudeMD, project
		}
		out = append(out, p)
	}
	for i, n := range notes {
		if rest, ok := strings.CutPrefix(n, "R2 stood down: window "); ok {
			label, tail, _ := strings.Cut(rest, " ")
			notes[i] = "R2 stood down: project window " + label + " under " + project + " " + tail
		}
	}
	if dropped {
		notes = append(notes, projectAllowNote)
	}
	return out, notes
}

// idOf is a proposal's ID: a project proposal hashes its project too, so the
// same fix for two projects carries two IDs, and a global ID is unchanged.
func idOf(p Proposal) string {
	if p.Project == "" {
		return proposalID(p.Rule, p.Target, p.Change)
	}
	h := sha256.Sum256([]byte(p.Rule + "\x00" + p.Target + "\x00" + p.Project + "\x00" + fold(p.Change)))
	return hex.EncodeToString(h[:6])
}

// proposalID is stable across runs and across cosmetic edits to the change.
func proposalID(rule, target, change string) string {
	h := sha256.Sum256([]byte(rule + "\x00" + target + "\x00" + fold(change)))
	return hex.EncodeToString(h[:6])
}

// fold lowercases and turns every run of non-letters and non-digits into one
// space, so "Don't  push!" and "don t push" compare equal.
func fold(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
			space = false
			continue
		}
		space = true
	}
	return b.String()
}

// sortedKeys returns a map's keys in order.
func sortedKeys[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
