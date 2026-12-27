package coach

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/store"
)

// Outcomes of a did-it-stick check.
const (
	OutcomeStuck        = "stuck"
	OutcomeHolding      = "holding"
	OutcomeNotYet       = "not_yet"
	OutcomeRegressed    = "regressed"
	OutcomeRemoved      = "removed"
	OutcomeEdited       = "edited"
	OutcomeUnmeasurable = "unmeasurable"
	// OutcomeNotFound is only for a tracked line, which has no comment to tell
	// an edit from a removal by.
	OutcomeNotFound = "not_found"
)

// StatusReapplySuggested marks a proposal whose earlier fix regressed or was
// removed; its Verdict says which.
const StatusReapplySuggested = "reapply_suggested"

// Noise floor: a change of NoiseEvents events or fewer, or of less than
// NoiseFraction of the baseline, is noise, not a trend.
const (
	NoiseEvents   = 2
	NoiseFraction = 0.25
)

// Files is the current content of the two files apply writes.
type Files struct {
	ClaudeMD string
	Allow    []string
}

// Verdict is one applied fix judged against the windows after it.
type Verdict struct {
	CheckedAt time.Time `json:"checked_at"`
	ID        string    `json:"id"`
	Rule      string    `json:"rule"`
	Title     string    `json:"title,omitempty"`
	// AppliedAt is when the words judged were written: the apply, or the last
	// rewording when Reworded is set.
	AppliedAt time.Time   `json:"applied_at"`
	Reworded  bool        `json:"reworded,omitempty"`
	Weeks     int         `json:"weeks_observed"`
	Present   bool        `json:"present"`
	Before    *WeekCount  `json:"before,omitempty"`
	After     []WeekCount `json:"after,omitempty"`
	Outcome   string      `json:"outcome"`
	Reason    string      `json:"reason"`
	// Metric is the gap a model-drafted fix (M1) was measured against.
	Metric *Metric `json:"metric,omitempty"`
	// Project is the project directory of a project fix, as its record names
	// it; empty for a global fix.
	Project string `json:"project,omitempty"`
	// Incomplete are the windows of After whose count is missing sessions.
	Incomplete []Incomplete `json:"incomplete,omitempty"`
	// Saved are the labels of the windows of a project whose numbers are the
	// saved week's, since sessions or transcripts of them are gone.
	Saved []string `json:"saved,omitempty"`
	// Earlier is what became of the words before the last rewording. It is for
	// showing, and is not saved.
	Earlier []Episode `json:"earlier,omitempty"`
	// Yours marks a verdict on a line the person wrote and tracks. Title then
	// names the problem and AppliedAt is the day the line counts from.
	Yours bool   `json:"yours,omitempty"`
	Line  string `json:"line,omitempty"`
	// NeedsFacets is the week a correction could be judged on, or against, if
	// every session of it had facets. It is for showing, and is not saved.
	NeedsFacets snapshot.Window `json:"-"`
}

// Incomplete is a window with sessions whose files are gone. Of is the files
// the fix is measured from: transcripts or facets, or sessions when some of a
// project's window are gone whole. Gap is the word a project check shows in
// place of the count.
type Incomplete struct {
	Window   string `json:"window"`
	Of       string `json:"of"`
	Read     int    `json:"read"`
	Expected int    `json:"expected"`
	Gap      string `json:"gap,omitempty"`
}

// The words for a window of a project that was not counted whole and has no
// count in the saved week either.
const (
	// GapNotSaved: no week is saved under its label and length, or one of a
	// version that did not save the numbers of each project.
	GapNotSaved = "not saved"
	// GapMixed: the saved week began before the fix or the line.
	GapMixed = "mixed"
	// GapNotKnown: transcripts were not read when the week was saved.
	GapNotKnown = "not known"
	// GapNotKept: a saved week does not hold what the rule counts.
	GapNotKept = "not kept"
)

// Loss is what the saved weeks say about one window of a project. The zero
// value is a window counted from disk with nothing seen to be gone.
type Loss struct {
	// Gone is how many sessions of the window are gone, transcript and
	// metadata, and are not in the numbers handed to CheckProject.
	Gone int
	// Gap is why the window has no count: one of the Gap words, or "".
	Gap string
	// Saved says that the window holds the numbers of the saved week.
	Saved bool
}

func (in Incomplete) text() string {
	return fmt.Sprintf("%d of %d %s read", in.Read, in.Expected, in.Of)
}

// Calls is a window's failed calls, and how many of its sessions had a
// transcript to read them from.
type Calls struct {
	Failures       []failures.Failure
	Read, Sessions int
}

// Active is the latest applied or reworded record of every ID not reverted
// since, in first-applied order.
func Active(recs []Record) []Record {
	return slices.DeleteFunc(lastRecords(recs), func(r Record) bool {
		return r.AppliedAt == nil || (r.Action != ActionApplied && (r.Action != ActionReworded || r.RewordedAt == nil))
	})
}

// lastRecords is the last record of every ID, in the order the IDs first came.
func lastRecords(recs []Record) []Record {
	last := map[string]Record{}
	var order []string
	for _, r := range recs {
		if _, ok := last[r.ID]; !ok {
			order = append(order, r.ID)
		}
		last[r.ID] = r
	}
	var out []Record
	for _, id := range order {
		out = append(out, last[id])
	}
	return out
}

// judgedFrom is the earliest a judged window can start. The day of a tracked
// line begins at midnight, and the week that ends the day before does so a
// second earlier, which is when the next one starts.
func (r Record) judgedFrom() time.Time {
	if r.Action == ActionTracked {
		return r.Since().Add(-time.Second)
	}
	return r.Since()
}

// WindowDays is the length of the windows the fix is judged on.
func (r Record) WindowDays() int {
	if r.Days == 0 {
		return 7
	}
	return r.Days
}

// JudgedWindows picks the windows a fix is judged on: base, the one its
// proposal came from, nil when snaps does not hold it, and after, those of the
// same length that start at or after the apply, or the last rewording.
func JudgedWindows(rec Record, snaps []snapshot.Snapshot) (base *snapshot.Snapshot, after []snapshot.Snapshot) {
	for i, s := range snaps {
		if s.Window.Days != rec.WindowDays() {
			continue
		}
		if s.Window.Label == rec.Label {
			base = &snaps[i]
		}
		if st, ok := windowStart(s); ok && !st.Before(rec.judgedFrom()) {
			after = append(after, s)
		}
	}
	return base, after
}

// Check judges one applied record. snaps may hold every snapshot; the
// baseline is the one at rec.Label and the compared windows are those of the
// same length that start at or after applied_at. calls returns a compared
// window's failures and is called only for a fix that counts them. Check never
// reads a file itself.
func Check(rec Record, snaps []snapshot.Snapshot, calls func(snapshot.Snapshot) Calls, files Files) Verdict {
	return CheckProject(rec, snaps, calls, func(snapshot.Snapshot) Loss { return Loss{} }, files)
}

// CheckProject is Check for a fix or a line of one project, whose windows are
// built from the sessions on disk. loss says what the saved weeks know of a
// window that disk does not: a session that is gone leaves nothing there.
func CheckProject(rec Record, snaps []snapshot.Snapshot, calls func(snapshot.Snapshot) Calls, loss func(snapshot.Snapshot) Loss, files Files) Verdict {
	v := Verdict{ID: rec.ID, Rule: rec.Rule, Title: rec.Title, AppliedAt: rec.Since(), Reworded: rec.RewordedAt != nil}
	if rec.Rule == RuleDrafted {
		v.Metric = rec.Metric
	}
	if rec.Action == ActionTracked {
		v.Yours, v.Line = true, rec.Change
	}
	base, after := JudgedWindows(rec, snaps)
	v.Weeks = len(after)
	if rec.Baseline != nil && len(rec.Baseline.Weeks) > 0 {
		b := rec.Baseline.Weeks[len(rec.Baseline.Weeks)-1]
		v.Before = &b
	}
	var reason string
	v.Present, reason = StillPresent(rec, files)
	if !v.Present {
		v.Outcome, v.Reason = OutcomeRemoved, reason
		if v.Yours {
			v.Outcome = OutcomeNotFound
		} else if editedWords(rec, files.ClaudeMD) != "" {
			v.Outcome = OutcomeEdited
		}
		return v
	}
	fails := func(s snapshot.Snapshot) []failures.Failure { return calls(s).Failures }
	var lost *Incomplete
	for _, s := range after {
		wc, err := Measure(rec, s, fails)
		if err != nil {
			v.Outcome, v.Reason = OutcomeUnmeasurable, err.Error()
			return v
		}
		v.After = append(v.After, wc)
		if loss(s).Saved {
			v.Saved = append(v.Saved, s.Window.Label)
		}
		if lost = incomplete(rec, s, calls, loss(s)); lost != nil {
			v.Incomplete = append(v.Incomplete, *lost)
		}
	}
	if len(after) == 0 {
		v.Outcome = OutcomeNotYet
		since := "applied"
		if v.Reworded {
			since = "reworded"
		}
		v.Reason = fmt.Sprintf("no complete %dd window since it was %s", rec.WindowDays(), since)
		if v.Yours {
			v.Reason = fmt.Sprintf("no complete %dd window since %s", rec.WindowDays(), v.sinceText())
		}
		return v
	}
	latest := after[len(after)-1]
	var before Loss
	if base != nil {
		before = loss(*base)
	}
	now := loss(latest)
	// A correction is counted in sessions, so half the facets give about half the
	// count. The baseline of a tracked line was counted when it had them all.
	var half *Incomplete
	if rec.Rule == RuleCorrection && v.Before != nil && base != nil && min(base.Sessions.Substantive, latest.Sessions.Substantive+now.Gone) >= MinRateSessions {
		// Facets cannot be made for a session that is gone.
		if lost != nil && now == (Loss{}) {
			v.NeedsFacets = latest.Window
		}
		if !v.Yours {
			half = incomplete(rec, *base, calls, before)
		}
		if half != nil {
			if before == (Loss{}) {
				v.NeedsFacets = base.Window
			}
		} else if whole, err := Measure(rec, *base, nil); err == nil {
			// The record may be from before the week had all its facets.
			v.Before.Count = max(v.Before.Count, whole.Count)
		}
	}
	rate := comparesRates(rec.Rule, rec.Metric)
	switch {
	case v.Before == nil:
		v.Outcome, v.Reason = OutcomeUnmeasurable, "the record has no baseline"
	case base == nil:
		v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("baseline snapshot %s (%dd) not found", rec.Label, rec.WindowDays())
	case before.Gone > 0 && (rate || half != nil || base.Sessions.Substantive < MinRateSessions):
		// Its count is on the record. How many sessions it had, and where their
		// facets were from, is not.
		v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("window %s: %d of its %d sessions are gone, and no saved week holds the project's numbers for it",
			base.Window.Label, before.Gone, base.Sessions.Substantive+before.Gone)
	default:
		v.compare(rec, *base, latest, half, lost, now.Gone)
		if before.Saved {
			v.Saved = append([]string{base.Window.Label}, v.Saved...)
		}
		// A week that could not be judged was not judged from a saved one.
		if now.Saved || before.Saved && v.Outcome != OutcomeUnmeasurable {
			v.Reason += ", from the saved week"
		}
	}
	return v
}

// compare sets the outcome from the baseline and the latest window. half is the
// baseline week of a correction when facets of it are missing, lost what is
// missing from the latest, and gone how many of its sessions are gone whole.
func (v *Verdict) compare(rec Record, base, latest snapshot.Snapshot, half, lost *Incomplete, gone int) {
	switch {
	case half != nil:
		v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("window %s: %s", half.Window, half.text())
	case lost != nil && lost.Read == 0:
		// Before the facet source, which a window without facets lacks too.
		v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("window %s: %s", lost.Window, lost.text())
	case comparesRates(rec.Rule, rec.Metric) && sources(base) != sources(latest):
		v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("facet source changed between %s (%s) and %s (%s)",
			base.Window.Label, sources(base), latest.Window.Label, sources(latest))
	default:
		latest.Sessions.Substantive += gone
		for _, s := range []snapshot.Snapshot{base, latest} {
			if s.Sessions.Substantive < MinRateSessions {
				v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("window %s has %d substantive sessions, fewer than %d",
					s.Window.Label, s.Sessions.Substantive, MinRateSessions)
				return
			}
		}
		rate, now := comparesRates(rec.Rule, rec.Metric), v.After[len(v.After)-1]
		v.Outcome, v.Reason = judge(rate, *v.Before, now)
		if lost == nil {
			return
		}
		// The least the whole window can have: nothing in the sessions not
		// read. A count is that already, a rate is spread over them.
		least := now
		least.Rate = now.Rate * float64(lost.Read) / float64(lost.Expected)
		o, _ := judge(rate, *v.Before, least)
		keep := o == OutcomeRegressed || (lost.enough() && filledOutcome(*v.Before, now, *lost) == v.Outcome)
		if rec.Rule == RuleCorrection {
			// The baseline is a full count, so the verdict only stands when it
			// would with the correction in every session not read.
			most := now
			most.Count += lost.Expected - lost.Read
			o, _ = judge(rate, *v.Before, most)
			keep = o == v.Outcome
		}
		if keep {
			v.NeedsFacets = snapshot.Window{}
			v.Reason += ", " + lost.text()
		} else {
			v.Outcome, v.Reason = OutcomeUnmeasurable, fmt.Sprintf("window %s: %s", lost.Window, lost.text())
		}
	}
}

// enough says whether the sessions read can speak for the window. Transcripts
// never can, nor the sessions left of a project's window: extract leaves facets
// out of a busy week by default, but a transcript or a session is only missing
// when it was deleted.
func (in Incomplete) enough() bool {
	return in.Of == "facets" && in.Read >= MinRateSessions && 2*in.Read >= in.Expected
}

// filledOutcome is the outcome of a rate when the sessions not read are taken to
// be as they were before the fix.
func filledOutcome(before, now WeekCount, lost Incomplete) string {
	unread := float64(lost.Expected - lost.Read)
	all := (now.Rate*float64(lost.Read) + before.Rate*unread) / float64(lost.Expected)
	return outcome(before.Rate, all, (all-before.Rate)*float64(now.Count))
}

// incomplete says how much of a window the fix is measured from is gone, nil
// when nothing is.
func incomplete(rec Record, s snapshot.Snapshot, calls func(snapshot.Snapshot) Calls, l Loss) *Incomplete {
	in := Incomplete{Window: s.Window.Label, Of: "facets", Read: s.Sessions.WithFacets, Expected: s.Sessions.Substantive, Gap: l.Gap}
	if rec.CountsCalls() {
		c := calls(s)
		in.Of, in.Read, in.Expected = "transcripts", c.Read, c.Sessions
	} else if l.Gone > 0 {
		// Facets are left out of a busy week, which enough allows for. A session
		// is only gone when it was deleted.
		in.Of = "sessions"
	}
	in.Expected += l.Gone
	if rec.Rule == RuleCorrection {
		// Facets of the builtin hold no corrections.
		in.Read = s.Sessions.FacetSource[store.SourceCanonical]
	}
	if in.Read >= in.Expected {
		return nil
	}
	return &in
}

// maxWindowDays bounds a recorded window length, so a hand-edited one cannot
// overflow the date arithmetic below and never reach now.
const maxWindowDays = 3660

// ProjectWindowEnds is where the windows a project fix is judged on end: base,
// the end of the day its label names (what --end means), and after, one end
// per whole window length later whose window starts at or after rec.Since and
// is complete at now, oldest first. The caller builds them from these, out of
// the project's sessions on disk. A saved week holds numbers for the project
// only for what is gone from there, which Loss says.
func ProjectWindowEnds(rec Record, now time.Time) (base time.Time, after []time.Time, err error) {
	day, err := time.Parse("2006-01-02", rec.Label)
	if err != nil {
		return time.Time{}, nil, fmt.Errorf("the record's label %q is not a date", rec.Label)
	}
	days := rec.WindowDays()
	if days < 0 {
		return time.Time{}, nil, fmt.Errorf("the record's window length is %d days", days)
	}
	if days > maxWindowDays {
		return time.Time{}, nil, fmt.Errorf("the record's window length is %d days, more than %d", days, maxWindowDays)
	}
	base = day.Add(24*time.Hour - time.Second)
	for start := base; ; {
		end := start.AddDate(0, 0, days)
		if end.After(now) {
			return base, after, nil
		}
		if !start.Before(rec.judgedFrom()) {
			after = append(after, end)
		}
		start = end
	}
}

// CountsCalls says whether the fix is counted in failed calls, which are read
// from transcripts. The others are counted from facets.
func (r Record) CountsCalls() bool {
	return r.Rule != RuleCorrection && !comparesRates(r.Rule, r.Metric)
}

// SavedWindow is the window s with what a saved week holds for the project in
// c: its sessions and where their facets were from, and what rec counts, the
// rate of R2 or the failed calls of R3 and R5 with the transcripts read for
// them. ok is false for a fix that is counted from something a saved week does
// not keep for a project: a correction is counted in quotes that carry no
// project, and a denied command by the command.
func SavedWindow(rec Record, s snapshot.Snapshot, c snapshot.ProjectCounts) (saved snapshot.Snapshot, calls Calls, ok bool) {
	with := 0
	for _, n := range c.FacetSource {
		with += n
	}
	s.Sessions.Substantive, s.Sessions.WithFacets, s.Sessions.FacetSource = c.Sessions, with, c.FacetSource
	calls = Calls{Read: c.TranscriptsRead, Sessions: c.Sessions}
	switch rec.Rule {
	case RuleFriction:
		for _, fr := range frictionRates {
			if fold(fr.change) == fold(rec.measured()) {
				// As the snapshot counts its friction rates.
				s.Rates = map[string]float64{fr.key: math.Round(100*float64(c.Friction[fr.label])/float64(max(with, 1))) / 100}
				return s, calls, true
			}
		}
	case RuleHarness, RuleShell:
		class, key, err := knownFailure(rec.Rule, rec.measured())
		if err != nil {
			return s, calls, false
		}
		f := failures.Failure{Class: class, Detail: key}
		if rec.Rule == RuleShell {
			f = failures.Failure{Class: class, ShellSignature: key}
		}
		for range c.Known[class+"/"+key] {
			calls.Failures = append(calls.Failures, f)
		}
		return s, calls, true
	}
	return s, calls, false
}

// comparesRates says whether a fix is judged on a per-session rate: R2, and a
// model-drafted fix for a friction gap.
func comparesRates(rule string, m *Metric) bool {
	return rule == RuleFriction || (rule == RuleDrafted && m != nil && m.Kind == MetricFriction)
}

// judge compares the baseline with the latest window. Lower is better for
// every rule. A rate (R2, or an M1 fix for a friction gap) is compared as a
// rate, and the shift is counted in events at the latest window's session
// count.
func judge(rate bool, before, after WeekCount) (string, string) {
	b, a, events := float64(before.Count), float64(after.Count), float64(after.Count-before.Count)
	unit := ""
	if rate {
		b, a, unit = before.Rate, after.Rate, "/session"
		events = (after.Rate - before.Rate) * float64(after.Count)
	}
	desc := fmt.Sprintf("%s%s to %s%s", num(b), unit, num(a), unit)
	o := outcome(b, a, events)
	if o == OutcomeHolding {
		desc += ", within the noise floor"
	}
	return o, desc
}

// outcome compares b before with a after, a shift of that many events.
func outcome(b, a, events float64) string {
	d := a - b
	if math.Abs(events) <= NoiseEvents || math.Abs(d) < NoiseFraction*b {
		return OutcomeHolding
	}
	if d < 0 {
		return OutcomeStuck
	}
	return OutcomeRegressed
}

func num(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// Measure is the rule's own measurement over one window.
func Measure(rec Record, s snapshot.Snapshot, fails func(snapshot.Snapshot) []failures.Failure) (WeekCount, error) {
	wc := WeekCount{Window: s.Window.Label}
	switch rec.Rule {
	case RuleCorrection:
		quotes, err := RepeatedQuotes(rec, s)
		if err != nil {
			return wc, err
		}
		wc.Count = len(quotes)
	case RuleFriction:
		for _, fr := range frictionRates {
			if fold(fr.change) == fold(rec.measured()) {
				wc.Count, wc.Rate = s.Sessions.Substantive, s.Rates[fr.key]
				return wc, nil
			}
		}
		return wc, errors.New("the change matches no watched friction rate")
	default:
		if m := rec.Metric; rec.Rule == RuleDrafted && m != nil && m.Kind == MetricFriction {
			// The snapshot's own denominator for friction rates.
			wc.Count = s.Sessions.Substantive
			wc.Rate = math.Round(100*float64(s.Friction[m.Key])/float64(max(s.Sessions.WithFacets, 1))) / 100
			return wc, nil
		}
		match, err := failureMatch(rec.Rule, rec.measured(), rec.Metric)
		if err != nil {
			return wc, err
		}
		if fails == nil {
			return wc, nil
		}
		for _, f := range fails(s) {
			if match(f) {
				wc.Count++
			}
		}
	}
	return wc, nil
}

// RepeatedQuotes is the quotes of s that repeat the correction an R1 fix is
// about, by the short ID of their session.
func RepeatedQuotes(rec Record, s snapshot.Snapshot) (map[string][]string, error) {
	q, err := strconv.Unquote(strings.TrimSpace(afterSep(rec.measured(), ": ")))
	if err != nil || fold(q) == "" {
		return nil, errors.New("the change names no correction quote")
	}
	key, prefix := fold(q), len([]rune(q)) >= maxQuoteRunes
	out := map[string][]string{}
	for _, c := range s.UserCorrections {
		f := fold(c.Quote)
		if f == key || (prefix && strings.HasPrefix(f, key)) {
			out[c.Session] = append(out[c.Session], c.Quote)
		}
	}
	return out, nil
}

// failureMatch says which failed calls a fix is about, for the rules that
// count them.
func failureMatch(rule, change string, m *Metric) (func(failures.Failure) bool, error) {
	switch rule {
	case RuleHarness, RuleShell:
		class, key, err := knownFailure(rule, change)
		if err != nil {
			return nil, err
		}
		field := func(f failures.Failure) string { return f.Detail }
		if rule == RuleShell {
			field = func(f failures.Failure) string { return f.ShellSignature }
		}
		return func(f failures.Failure) bool { return f.Class == class && field(f) == key }, nil
	case RuleDenied:
		key := deniedKey(change)
		if key == "" {
			return nil, errors.New("the change names no command")
		}
		return func(f failures.Failure) bool {
			return f.Class == failures.ClassClassifierDenied && f.Tool == "Bash" && commandKey(f.Command) == key
		}, nil
	case RuleDrafted:
		if m == nil || m.Kind != MetricFailure {
			return nil, errors.New("the drafted fix carries no metric")
		}
		return func(f failures.Failure) bool { return f.Class == m.Class && gapFailureKey(f) == m.Key }, nil
	}
	return nil, fmt.Errorf("unknown rule %q", rule)
}

// knownFailure is the class and the fixed name of the failed calls an R3 or R5
// change is about. A saved week counts them for each project as class/name.
func knownFailure(rule, change string) (class, key string, err error) {
	fixes := harnessFixes
	class = failures.ClassHarnessRule
	if rule == RuleShell {
		fixes, class = shellFixes, failures.ClassShellError
	}
	for k, fix := range fixes {
		if fold(fix.change) == fold(change) {
			key = k
		}
	}
	if key == "" {
		return "", "", errors.New("the change matches no known signature")
	}
	return class, key, nil
}

// deniedKey is the command an R4 change names: inside Bash(...:*) for an
// allow rule, else between the first backticks.
func deniedKey(change string) string {
	if k, ok := allowKey(change); ok {
		return k
	}
	parts := strings.SplitN(change, "`", 3)
	if len(parts) < 3 {
		return ""
	}
	return parts[1]
}

func allowKey(change string) (string, bool) {
	k, ok := strings.CutPrefix(change, "Bash(")
	if !ok || !strings.HasSuffix(k, ":*)") {
		return "", false
	}
	return strings.TrimSuffix(k, ":*)"), true
}

func afterSep(s, sep string) string {
	if i := strings.Index(s, sep); i >= 0 {
		return s[i+len(sep):]
	}
	return ""
}

// StillPresent says whether the applied change is still in place as recorded,
// and why not.
func StillPresent(rec Record, files Files) (bool, string) {
	if rec.Action == ActionTracked {
		if lines, _ := likeLine(files.ClaudeMD, rec.Change); len(lines) == 0 {
			return false, "no whole line of CLAUDE.md says this any more"
		}
		return true, ""
	}
	if filepath.Base(rec.Target) == "settings.json" {
		for _, a := range files.Allow {
			if strings.TrimSpace(a) == rec.Change {
				return true, ""
			}
		}
		return false, "permissions.allow no longer lists " + rec.Change
	}
	if editedWords(rec, files.ClaudeMD) != "" {
		dir := ""
		if rec.Project != "" {
			dir = "--project DIR "
		}
		return false, "its words were changed by hand; coach accept " + dir + rec.ID + " takes them as the fix"
	}
	marker := strings.Contains(files.ClaudeMD, managedMarker(rec.ID))
	f := fold(rec.Change)
	block := f != "" && strings.Contains(fold(files.ClaudeMD), f)
	switch {
	case !marker && !block:
		return false, "CLAUDE.md no longer has its comment or its block"
	case !marker:
		return false, "CLAUDE.md no longer has its managed comment"
	case !block:
		return false, "CLAUDE.md keeps the comment but its block is gone"
	}
	return true, ""
}

// windowStart is the snapshot's start time, falling back to the label date
// minus the window length for snapshots without one.
func windowStart(s snapshot.Snapshot) (time.Time, bool) {
	if t, err := time.Parse(time.RFC3339, s.Window.Start); err == nil {
		return t, true
	}
	t, err := time.Parse("2006-01-02", s.Window.Label)
	if err != nil {
		return time.Time{}, false
	}
	return t.AddDate(0, 0, -s.Window.Days), true
}

// AppendChecks appends one line per verdict to <reportsDir>/coach/checks.jsonl.
// Earlier lines are never rewritten, so the verdict history is kept.
func AppendChecks(reportsDir string, vs []Verdict) error {
	return appendVerdicts(reportsDir, "checks.jsonl", vs)
}

// rewordedID ends the saved ID of a verdict on new words. A binary from before
// coach reword knows only the first words, and would take it for theirs.
const rewordedID = ":reworded"

func appendVerdicts(reportsDir, name string, vs []Verdict) error {
	for _, v := range vs {
		if v.Reworded {
			v.ID += rewordedID
		}
		if err := appendJSONL(reportsDir, name, v); err != nil {
			return err
		}
	}
	return nil
}

// projectChecks is one project's verdict file, relative to <reportsDir>/coach.
// Global readers never open it.
func projectChecks(project string) (string, error) {
	if project == "" {
		return "", errors.New("project is empty")
	}
	return filepath.Join("projects", ProjectKey(project), "checks.jsonl"), nil
}

// AppendProjectChecks is AppendChecks for one project's fixes, to
// <reportsDir>/coach/projects/<ProjectKey(project)>/checks.jsonl.
func AppendProjectChecks(reportsDir, project string, vs []Verdict) error {
	name, err := projectChecks(project)
	if err != nil {
		return err
	}
	return appendVerdicts(reportsDir, name, vs)
}

// LatestVerdicts reads checks.jsonl and returns the newest verdict per ID,
// passing over an unmeasurable or edited one when the same words were measured
// before. A missing file is no verdicts.
func LatestVerdicts(reportsDir string) (map[string]Verdict, error) {
	return latest(AllVerdicts(reportsDir))
}

// LatestProjectVerdicts is LatestVerdicts for one project's fixes.
func LatestProjectVerdicts(reportsDir, project string) (map[string]Verdict, error) {
	return latest(AllProjectVerdicts(reportsDir, project))
}

func latest(vs []Verdict, err error) (map[string]Verdict, error) {
	if err != nil {
		return nil, err
	}
	out, measured := map[string]Verdict{}, map[string]Verdict{}
	for _, v := range vs {
		if v.measured() {
			measured[v.ID] = v
		}
		if m, ok := measured[v.ID]; ok && (v.Outcome == OutcomeUnmeasurable || v.Outcome == OutcomeEdited) && m.AppliedAt.Equal(v.AppliedAt) {
			v = m
		}
		out[v.ID] = v
	}
	return out, nil
}

// measured says whether the verdict compares two windows. A removed one does
// not: a later verdict that is not removed means the fix was put back.
func (v Verdict) measured() bool {
	switch v.Outcome {
	case OutcomeStuck, OutcomeHolding, OutcomeRegressed:
		return true
	}
	return false
}

// TrendMetric is the trend chart a fix targets: the rate R2 watches, the
// friction rate for R1, the self-inflicted share for R3 and R5, failures per
// session for R4, and for a model-drafted fix the friction rate or failures
// per session, by the kind of gap it was drafted for.
func TrendMetric(rec Record) string {
	switch rec.Rule {
	case RuleCorrection:
		return snapshot.RateFrictionPerSession
	case RuleFriction:
		for _, fr := range frictionRates {
			if fold(fr.change) == fold(rec.measured()) {
				return fr.key
			}
		}
	case RuleHarness, RuleShell:
		return "self_inflicted_pct"
	case RuleDenied:
		return "failures_per_session"
	case RuleDrafted:
		if rec.Metric == nil {
			return ""
		}
		switch rec.Metric.Kind {
		case MetricFriction:
			return snapshot.RateFrictionPerSession
		case MetricFailure:
			return "failures_per_session"
		}
	}
	return ""
}
