package coach

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

// OutcomeReverted and OutcomeUnchecked are episode outcomes that no check
// writes: a revert closes an episode before coach check sees it, and an
// episode no check reached says nothing yet.
const (
	OutcomeReverted  = "reverted"
	OutcomeUnchecked = "unchecked"
)

// AllVerdicts reads every line of checks.jsonl in file order. A missing file
// is no verdicts.
func AllVerdicts(reportsDir string) ([]Verdict, error) {
	return readVerdicts(filepath.Join(reportsDir, "coach", "checks.jsonl"))
}

// AllProjectVerdicts is AllVerdicts for one project's checks.jsonl.
func AllProjectVerdicts(reportsDir, project string) ([]Verdict, error) {
	name, err := projectChecks(project)
	if err != nil {
		return nil, err
	}
	return readVerdicts(filepath.Join(reportsDir, "coach", name))
}

func readVerdicts(path string) ([]Verdict, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Verdict
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var v Verdict
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			return nil, fmt.Errorf("reading checks.jsonl: %w", err)
		}
		if v.Reworded {
			v.ID = strings.TrimSuffix(v.ID, rewordedID)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// ProposedWeeks maps each proposal ID to the sorted, de-duplicated window
// labels whose proposals file listed it with a status other than
// already_present. Files whose name carries no label are skipped.
func ProposedWeeks(reportsDir string) (map[string][]string, error) {
	return proposedWeeks(filepath.Join(reportsDir, "coach"))
}

// ProjectProposedWeeks is ProposedWeeks for one project's proposals files.
func ProjectProposedWeeks(reportsDir, project string) (map[string][]string, error) {
	if project == "" {
		return nil, errors.New("project is empty")
	}
	return proposedWeeks(filepath.Join(reportsDir, "coach", "projects", ProjectKey(project)))
}

func proposedWeeks(dir string) (map[string][]string, error) {
	out := map[string][]string{}
	names, err := filepath.Glob(filepath.Join(dir, "proposals-*.json"))
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]bool{}
	for _, n := range names {
		label := LabelOf(n)
		if label == "" {
			continue
		}
		res, _, err := LoadProposals("", n)
		if err != nil {
			return nil, err
		}
		for _, p := range res.Proposals {
			if p.Status == StatusAlreadyPresent {
				continue
			}
			if seen[p.ID] == nil {
				seen[p.ID] = map[string]bool{}
			}
			seen[p.ID][label] = true
		}
	}
	for id, labels := range seen {
		out[id] = sortedKeys(labels)
	}
	return out, nil
}

// Kind is the grain the coach learns at: the rule and the target it writes.
// R2, R3 and R5 changes are fixed text, so their proposal ID already names
// one instruction; the kind groups them so "this kind of fix sticks" can
// carry over to the next fix of the same kind. R4 allow rules and R4 notes
// are different kinds.
func Kind(rule, target string) string { return rule + ":" + target }

// KindOf is Kind for any proposal or record: a drafted fix (M1) with a
// metric learns at its gap, M1:<gap key>, since its text and so its ID
// change from week to week while the gap it answers does not.
func KindOf(rule, target string, m *Metric) string {
	if rule == RuleDrafted && m != nil {
		return RuleDrafted + ":" + m.GapKey()
	}
	return Kind(rule, target)
}

// Episode is one apply of a fix or one rewording of it, closed by the next
// revert, rewording or apply of the same ID.
type Episode struct {
	AppliedAt time.Time `json:"applied_at"`
	// Reworded says a rewording opened it, at AppliedAt.
	Reworded bool `json:"reworded,omitempty"`
	// Label is the window of the proposals the apply came from.
	Label    string     `json:"label,omitempty"`
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	// Outcome is reverted when a revert closed the episode, else the latest
	// verdict checked inside it, passing over an unmeasurable one when an
	// earlier one was stuck, holding or regressed, else unchecked.
	Outcome string   `json:"outcome"`
	Verdict *Verdict `json:"verdict,omitempty"`
}

// FixHistory is one proposal ID's track record.
type FixHistory struct {
	ID       string    `json:"id"`
	Rule     string    `json:"rule"`
	Kind     string    `json:"kind"`
	Title    string    `json:"title,omitempty"`
	Episodes []Episode `json:"episodes"`
	// Outcomes counts one outcome per apply, whatever its rewordings.
	Outcomes map[string]int `json:"outcomes"`
	// Latest is the newest verdict of the ID, whatever episode it fell in.
	Latest *Verdict `json:"latest,omitempty"`
	// WeeksProposed are the window labels that proposed it; WeeksIgnored
	// counts those with no episode open at that label. It is shown, never
	// scored: a busy week is not a rejection.
	WeeksProposed []string `json:"weeks_proposed"`
	WeeksIgnored  int      `json:"weeks_ignored"`
}

// KindHistory sums the applies of every fix of one kind.
type KindHistory struct {
	Kind         string `json:"kind"`
	Fixes        int    `json:"fixes"`
	Stuck        int    `json:"stuck"`
	Holding      int    `json:"holding"`
	Regressed    int    `json:"regressed"`
	Removed      int    `json:"removed"`
	Reverted     int    `json:"reverted"`
	Unmeasurable int    `json:"unmeasurable"`
	NotYet       int    `json:"not_yet"`
	Unchecked    int    `json:"unchecked"`
	Edited       int    `json:"edited"`
	// Decided counts the outcomes that say something about the fix: stuck,
	// holding, regressed, removed and reverted.
	Decided int `json:"decided"`
}

// History is every applied fix and every kind, sorted by kind then ID, and
// the model-drafted fixes (M1) of every gap summed as one record.
type History struct {
	Fixes []FixHistory  `json:"fixes"`
	Kinds []KindHistory `json:"kinds"`
	// Drafted sums every M1 kind; its Kind is M1.
	Drafted KindHistory `json:"drafted"`
}

// DraftedLine is the overall record of model drafts, for example "model
// drafts overall: 1 stuck, 3 rejected of 4 decided". Rejected counts the
// regressed, removed and reverted episodes.
func (h History) DraftedLine() string {
	d := h.Drafted
	return fmt.Sprintf("model drafts overall: %d stuck, %d rejected of %d decided", d.Stuck, d.Regressed+d.Removed+d.Reverted, d.Decided)
}

// ByID is the fix with the given ID.
func (h History) ByID(id string) (FixHistory, bool) {
	for _, f := range h.Fixes {
		if f.ID == id {
			return f, true
		}
	}
	return FixHistory{}, false
}

// ByKind is the summary of the given kind.
func (h History) ByKind(kind string) (KindHistory, bool) {
	for _, k := range h.Kinds {
		if k.Kind == kind {
			return k, true
		}
	}
	return KindHistory{}, false
}

// recordTime is when a record happened: applied_at, reworded_at or reverted_at.
func recordTime(r Record) time.Time {
	switch {
	case r.Action == ActionApplied && r.AppliedAt != nil:
		return *r.AppliedAt
	case r.Action == ActionReverted && r.RevertedAt != nil:
		return *r.RevertedAt
	case r.Action == ActionReworded && r.RewordedAt != nil:
		return *r.RewordedAt
	}
	return time.Time{}
}

// actionOrder is the order actions of the same moment happened in.
var actionOrder = map[string]int{ActionApplied: 0, ActionReworded: 1, ActionReverted: 2}

// sortRecords puts the records of one ID in the order they happened, whatever
// order they were read in.
func sortRecords(rs []Record) {
	sort.SliceStable(rs, func(i, j int) bool {
		ti, tj := recordTime(rs[i]), recordTime(rs[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		if rs[i].Action != rs[j].Action {
			return actionOrder[rs[i].Action] < actionOrder[rs[j].Action]
		}
		if rs[i].Label != rs[j].Label {
			return rs[i].Label < rs[j].Label
		}
		return rs[i].SHA256 < rs[j].SHA256
	})
}

// targetOf is the proposal target a record wrote. A project's CLAUDE.md has
// the global one's file name, so the project field is what tells them apart.
func targetOf(r Record) string {
	if r.Project != "" {
		return TargetProjectClaudeMD
	}
	if filepath.Base(r.Target) == "settings.json" {
		return TargetSettingsAllow
	}
	return TargetClaudeMD
}

// laterVerdict orders verdicts by checked_at, then by their content, so the
// latest is the same whatever order they were read in.
func laterVerdict(a, b Verdict) bool {
	if !a.CheckedAt.Equal(b.CheckedAt) {
		return a.CheckedAt.After(b.CheckedAt)
	}
	if a.Outcome != b.Outcome {
		return a.Outcome > b.Outcome
	}
	return a.Reason > b.Reason
}

// BuildHistory reads the apply records, every verdict and the weeks each ID
// was proposed into a track record per fix and per kind. It is pure, and the
// order of its inputs never changes the result. Reverts are read from the
// records, since a reverted fix gets no verdict, and the repeated weekly
// verdicts of one episode count once.
func BuildHistory(recs []Record, verdicts []Verdict, proposed map[string][]string) History {
	byID := map[string][]Record{}
	for _, r := range recs {
		byID[r.ID] = append(byID[r.ID], r)
	}
	vByID := map[string][]Verdict{}
	for _, v := range verdicts {
		vByID[v.ID] = append(vByID[v.ID], v)
	}
	h := History{Fixes: []FixHistory{}, Kinds: []KindHistory{}, Drafted: KindHistory{Kind: RuleDrafted}}
	for _, id := range sortedKeys(byID) {
		rs := append([]Record(nil), byID[id]...)
		sortRecords(rs)
		f := FixHistory{ID: id, Episodes: []Episode{}, Outcomes: map[string]int{}, WeeksProposed: []string{}}
		target := ""
		var metric *Metric
		for _, r := range rs {
			if r.Rule != "" {
				f.Rule = r.Rule
			}
			if r.Action != ActionApplied {
				continue
			}
			target = targetOf(r)
			if r.Metric != nil {
				metric = r.Metric
			}
			if r.Title != "" {
				f.Title = r.Title
			}
		}
		if target == "" && len(rs) > 0 {
			target = targetOf(rs[len(rs)-1])
		}
		f.Kind = KindOf(f.Rule, target, metric)
		f.Episodes = episodes(rs, vByID[id])
		for _, o := range applyOutcomes(f.Episodes) {
			f.Outcomes[o]++
		}
		for _, v := range vByID[id] {
			if f.Latest == nil || laterVerdict(v, *f.Latest) {
				v := v
				f.Latest = &v
			}
		}
		seen := map[string]bool{}
		for _, l := range proposed[id] {
			seen[l] = true
		}
		f.WeeksProposed = append(f.WeeksProposed, sortedKeys(seen)...)
		for _, l := range f.WeeksProposed {
			if !openAt(f.Episodes, l) {
				f.WeeksIgnored++
			}
		}
		h.Fixes = append(h.Fixes, f)
	}
	sort.SliceStable(h.Fixes, func(i, j int) bool {
		if h.Fixes[i].Kind != h.Fixes[j].Kind {
			return h.Fixes[i].Kind < h.Fixes[j].Kind
		}
		return h.Fixes[i].ID < h.Fixes[j].ID
	})
	for _, f := range h.Fixes {
		if n := len(h.Kinds); n == 0 || h.Kinds[n-1].Kind != f.Kind {
			h.Kinds = append(h.Kinds, KindHistory{Kind: f.Kind})
		}
		h.Kinds[len(h.Kinds)-1].add(f)
		if f.Rule == RuleDrafted {
			h.Drafted.add(f)
		}
	}
	return h
}

// add counts one fix's applies into the summary.
func (k *KindHistory) add(f FixHistory) {
	k.Fixes++
	k.Stuck += f.Outcomes[OutcomeStuck]
	k.Holding += f.Outcomes[OutcomeHolding]
	k.Regressed += f.Outcomes[OutcomeRegressed]
	k.Removed += f.Outcomes[OutcomeRemoved]
	k.Reverted += f.Outcomes[OutcomeReverted]
	k.Unmeasurable += f.Outcomes[OutcomeUnmeasurable]
	k.NotYet += f.Outcomes[OutcomeNotYet]
	k.Unchecked += f.Outcomes[OutcomeUnchecked]
	k.Edited += f.Outcomes[OutcomeEdited]
	k.Decided = k.Stuck + k.Holding + k.Regressed + k.Removed + k.Reverted
}

// episodes walks one ID's records in time order. An apply opens an episode
// and closes any open one, and so does a rewording, which leaves the words
// before it the verdict they had; a revert closes the open one. An apply
// without a time is skipped, as Active skips it. Words edited by hand and
// accepted were never removed: a check from before `edited` calls them that.
func episodes(rs []Record, vs []Verdict) []Episode {
	out := []Episode{}
	open := -1
	edited := map[int]bool{}
	closeOpen := func(at time.Time, reverted bool) {
		if open < 0 {
			return
		}
		at = at.UTC()
		out[open].ClosedAt = &at
		if reverted {
			out[open].Outcome = OutcomeReverted
		}
		open = -1
	}
	for _, r := range rs {
		switch {
		case r.Action == ActionReverted:
			closeOpen(recordTime(r), true)
		case r.Action == ActionApplied && r.AppliedAt != nil:
			closeOpen(*r.AppliedAt, false)
			out = append(out, Episode{AppliedAt: r.AppliedAt.UTC(), Label: r.Label})
			open = len(out) - 1
		case r.Action == ActionReworded && r.RewordedAt != nil:
			edited[open] = r.ByHand
			closeOpen(*r.RewordedAt, false)
			out = append(out, Episode{AppliedAt: r.RewordedAt.UTC(), Reworded: true, Label: r.Label})
			open = len(out) - 1
		}
	}
	for i := range out {
		e := &out[i]
		if e.Outcome == OutcomeReverted {
			continue
		}
		var best, measured *Verdict
		for _, v := range vs {
			if v.CheckedAt.Before(e.AppliedAt) || (e.ClosedAt != nil && !v.CheckedAt.Before(*e.ClosedAt)) {
				continue
			}
			if edited[i] && v.Outcome == OutcomeRemoved {
				continue
			}
			v := v
			if best == nil || laterVerdict(v, *best) {
				best = &v
			}
			if v.measured() && (measured == nil || laterVerdict(v, *measured)) {
				measured = &v
			}
		}
		if best != nil && (best.Outcome == OutcomeUnmeasurable || best.Outcome == OutcomeEdited) && measured != nil {
			best = measured
		}
		e.Outcome = OutcomeUnchecked
		if best != nil {
			e.Outcome, e.Verdict = best.Outcome, best
		}
	}
	return out
}

// applyOutcomes is the outcome of each apply: that of its current words, or of
// the words before them while the current ones have no decided one. So a
// rewording alone never moves the ranking.
func applyOutcomes(es []Episode) []string {
	var out []string
	for _, e := range es {
		if n := len(out) - 1; n < 0 || !e.Reworded {
			out = append(out, e.Outcome)
		} else if decided(e.Outcome) || !decided(out[n]) {
			out[n] = e.Outcome
		}
	}
	return out
}

// decided says whether an outcome says something about the fix.
func decided(outcome string) bool {
	switch outcome {
	case OutcomeStuck, OutcomeHolding, OutcomeRegressed, OutcomeRemoved, OutcomeReverted:
		return true
	}
	return false
}

// openAt says whether an episode was open at window label l: it started at
// or before l (by the window its proposals came from, else the day it was
// applied) and had not closed before l.
func openAt(es []Episode, l string) bool {
	for _, e := range es {
		start := e.Label
		if start == "" {
			start = e.AppliedAt.Format("2006-01-02")
		}
		if start > l {
			continue
		}
		if e.ClosedAt == nil || e.ClosedAt.Format("2006-01-02") >= l {
			return true
		}
	}
	return false
}

// lastOutcome is the outcome of the newest apply, or - when none is known.
func (f FixHistory) lastOutcome() string {
	if n := len(f.Episodes); n > 0 {
		return f.Episodes[n-1].Outcome
	}
	return "-"
}

// applies is how many of the fix's episodes are applies, not rewordings.
func (f FixHistory) applies() int {
	n := 0
	for _, e := range f.Episodes {
		if !e.Reworded {
			n++
		}
	}
	return n
}

const kindColumns = "KIND\tFIXES\tDECIDED\tSTUCK\tHOLDING\tREGRESSED\tREMOVED\tREVERTED\tOTHER"

// counts is the kind's cells under kindColumns, after its name.
func (k KindHistory) counts() string {
	return fmt.Sprintf("%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d", k.Fixes, k.Decided, k.Stuck, k.Holding,
		k.Regressed, k.Removed, k.Reverted, k.NotYet+k.Unmeasurable+k.Unchecked+k.Edited)
}

// HistoryText is the two tables coach history prints: one row per kind,
// then one row per fix.
func HistoryText(h History) string {
	if len(h.Fixes) == 0 {
		return "no applied fixes yet\n"
	}
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, kindColumns)
	for _, k := range h.Kinds {
		fmt.Fprintf(tw, "%s\t%s\n", k.Kind, k.counts())
	}
	tw.Flush()
	if h.Drafted.Fixes > 0 {
		fmt.Fprintf(&b, "\n%s (%s)\n", h.DraftedLine(), plural(h.Drafted.Fixes, "fix", "fixes"))
	}
	b.WriteString("\n")
	tw = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tRULE\tTITLE\tEPISODES\tLAST OUTCOME\tWEEKS PROPOSED\tWEEKS IGNORED")
	for _, f := range h.Fixes {
		title := f.Title
		if title == "" {
			title = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%d\t%d\n", f.ID, f.Rule, title, len(f.Episodes), f.lastOutcome(),
			len(f.WeeksProposed), f.WeeksIgnored)
	}
	tw.Flush()
	sep := "\n"
	for _, f := range h.Fixes {
		for i, e := range f.Episodes {
			if i+1 < len(f.Episodes) && f.Episodes[i+1].Reworded {
				fmt.Fprintf(&b, "%s%s  %s\n", sep, f.ID, e.earlierText())
				sep = ""
			} else if e.Reworded {
				fmt.Fprintf(&b, "%s  reworded %s: %s\n", f.ID, e.AppliedAt.Format("2006-01-02"), e.outcomeText())
			}
		}
	}
	b.WriteString("\nOTHER counts not_yet, unmeasurable, edited and unchecked. WEEKS IGNORED is shown, never scored.\n")
	return b.String()
}

// RecordedProjects is every project directory named in applied.jsonl, once,
// sorted. Unlike AppliedProjects it keeps a project whose every fix was
// reverted: that is the clearest sign a kind of fix does not work.
func RecordedProjects(reportsDir string) ([]string, error) {
	recs, err := allRecords(reportsDir)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, r := range recs {
		if r.Project != "" {
			seen[r.Project] = true
		}
	}
	return sortedKeys(seen), nil
}

// ProjectHistory is one project's track record, or why it could not be read.
type ProjectHistory struct {
	Project string `json:"project"`
	// Found says whether the directory still exists.
	Found   bool     `json:"found"`
	History *History `json:"history,omitempty"`
	Error   string   `json:"error,omitempty"`
}

// rejected says whether the newest apply of any fix regressed, was removed or
// was reverted.
func (p ProjectHistory) rejected() bool {
	if p.History == nil {
		return false
	}
	for _, f := range p.History.Fixes {
		switch f.lastOutcome() {
		case OutcomeRegressed, OutcomeRemoved, OutcomeReverted:
			return true
		}
	}
	return false
}

// KindAcross sums one kind of fix over every project that tried it.
type KindAcross struct {
	KindHistory
	Projects int `json:"projects"`
	// decidedIn is how many of them have a decided outcome.
	decidedIn int
}

// ProjectsHistory is every project's track record and the kinds summed over
// them. It is for reading only: ranking never sees it.
type ProjectsHistory struct {
	Projects []ProjectHistory `json:"projects"`
	Kinds    []KindAcross     `json:"kinds"`
}

// BuildProjectsHistory puts projects with a rejected fix first, then orders
// by path, and sums the kinds, the most decided first, then by name. A
// project that could not be read is listed and adds nothing to the sums.
func BuildProjectsHistory(projects []ProjectHistory) ProjectsHistory {
	out := ProjectsHistory{Projects: append([]ProjectHistory{}, projects...), Kinds: []KindAcross{}}
	sort.SliceStable(out.Projects, func(i, j int) bool {
		a, b := out.Projects[i], out.Projects[j]
		if a.rejected() != b.rejected() {
			return a.rejected()
		}
		return a.Project < b.Project
	})
	byKind := map[string]*KindAcross{}
	for _, p := range out.Projects {
		if p.History == nil {
			continue
		}
		for _, k := range p.History.Kinds {
			sum := byKind[k.Kind]
			if sum == nil {
				sum = &KindAcross{KindHistory: KindHistory{Kind: k.Kind}}
				byKind[k.Kind] = sum
			}
			sum.Projects++
			if k.Decided > 0 {
				sum.decidedIn++
			}
			sum.Fixes += k.Fixes
			sum.Stuck += k.Stuck
			sum.Holding += k.Holding
			sum.Regressed += k.Regressed
			sum.Removed += k.Removed
			sum.Reverted += k.Reverted
			sum.Unmeasurable += k.Unmeasurable
			sum.NotYet += k.NotYet
			sum.Unchecked += k.Unchecked
			sum.Edited += k.Edited
			sum.Decided += k.Decided
		}
	}
	for _, kind := range sortedKeys(byKind) {
		out.Kinds = append(out.Kinds, *byKind[kind])
	}
	sort.SliceStable(out.Kinds, func(i, j int) bool { return out.Kinds[i].Decided > out.Kinds[j].Decided })
	return out
}

// A kind gets a sentence only from this many decided outcomes in this many
// projects: fewer say more about one project than about the kind.
const (
	minAcrossDecided  = 3
	minAcrossProjects = 2
)

// ProjectsHistoryText is what coach history --projects prints: the fixes of
// each project, the kinds summed over them, and one sentence per kind with
// enough outcomes.
func ProjectsHistoryText(h ProjectsHistory) string {
	if len(h.Projects) == 0 {
		return "no applied fixes for any project\n"
	}
	var b strings.Builder
	for _, p := range h.Projects {
		b.WriteString(Printable(p.Project))
		if !p.Found {
			b.WriteString("  (directory not found)")
		}
		b.WriteString("\n")
		if p.History == nil {
			fmt.Fprintf(&b, "  error: %s\n\n", Printable(p.Error))
			continue
		}
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, f := range p.History.Fixes {
			title := f.Title
			if title == "" {
				title = "-"
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\tapplied %s\n", Printable(f.ID), Printable(title), Printable(f.lastOutcome()),
				plural(f.applies(), "time", "times"))
		}
		tw.Flush()
		b.WriteString("\n")
	}
	if len(h.Kinds) > 0 {
		tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, kindColumns+"\tPROJECTS")
		for _, k := range h.Kinds {
			fmt.Fprintf(tw, "%s\t%s\t%d\n", Printable(k.Kind), k.counts(), k.Projects)
		}
		tw.Flush()
		b.WriteString("\n")
		said := false
		for _, k := range h.Kinds {
			if k.Decided >= minAcrossDecided && k.decidedIn >= minAcrossProjects {
				said = true
				fmt.Fprintf(&b, "%s: %d of %d decided held or stuck, in %d projects\n",
					Printable(k.Kind), k.Holding+k.Stuck, k.Decided, k.decidedIn)
			}
		}
		if said {
			b.WriteString("\n")
		}
		b.WriteString("OTHER counts not_yet, unmeasurable, edited and unchecked.\n")
	}
	b.WriteString("For reading only: each project still learns only from its own fixes.\n")
	return b.String()
}
