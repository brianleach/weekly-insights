package coach

import (
	"fmt"
	"strconv"
	"strings"
)

// The learned ranking. Every number that moves a proposal is one of these
// constants or a count from the History, and all of them are printed beside
// the proposal, so a reader can redo the score by hand:
//
//	Score = Base * FactorPct / 100   (integer arithmetic, rounding down)
//	FactorPct = 100 + StuckBonusPct*stuck - RejectPenaltyPct*(regressed+removed+reverted)
//	            clamped to [MinFactorPct, MaxFactorPct]
//
// where the counts are the kind's decided outcomes, one per apply whatever
// its rewordings. Holding is neutral. A
// kind with fewer than MinDecided decided fixes keeps FactorPct 100: one
// outcome is too small a sample to move anything. There are no decay curves
// and no stored parameters: the same history gives the same order.
const (
	// MinDecided is the decided fixes a kind needs before history moves its
	// rank.
	MinDecided = 2
	// StuckBonusPct is added to the factor per stuck episode of the kind.
	StuckBonusPct = 50
	// RejectPenaltyPct is taken off per regressed, removed or reverted
	// episode of the kind.
	RejectPenaltyPct = 50
	// MinFactorPct and MaxFactorPct clamp the factor.
	MinFactorPct = 25
	MaxFactorPct = 200
	// DemoteAtPct is the factor at or below which a proposal is demoted:
	// ranked below every proposal that is not, above already_present.
	DemoteAtPct = 50
	// RejectLimit is the rejections (reverted episodes plus removed
	// outcomes) of one ID that suppress it.
	RejectLimit = 2
	// SuppressKindDecided is the decided fixes a kind needs before it can be
	// suppressed as a whole: with none stuck and at least three quarters of
	// them regressed, removed or reverted.
	SuppressKindDecided = 4
)

// Learning states.
const (
	StateThinHistory = "thin_history"
	StateBoosted     = "boosted"
	StateNeutral     = "neutral"
	StateDemoted     = "demoted"
	StateSuppressed  = "suppressed"
)

// Learning is how the history moved one proposal: the score before it, the
// factor, the counts the factor came from, and why.
type Learning struct {
	// Base is the score without history: count times the rule's weight.
	Base int `json:"base"`
	// FactorPct is the history factor in percent; Score is
	// Base * FactorPct / 100.
	FactorPct int       `json:"factor_pct"`
	Kind      string    `json:"kind"`
	KindTally KindTally `json:"kind_tally"`
	FixTally  FixTally  `json:"fix_tally"`
	State     string    `json:"state"`
	Reasons   []string  `json:"reasons"`
}

// KindTally is the decided outcomes of every fix of the proposal's kind.
type KindTally struct {
	Stuck     int `json:"stuck"`
	Holding   int `json:"holding"`
	Regressed int `json:"regressed"`
	Removed   int `json:"removed"`
	Reverted  int `json:"reverted"`
	Decided   int `json:"decided"`
}

// FixTally is the proposal's own ID: its apply episodes, and its rejections,
// the reverted episodes plus the removed outcomes.
type FixTally struct {
	Episodes   int `json:"episodes"`
	Rejections int `json:"rejections"`
}

// rejections is the kind's regressed, removed and reverted episodes.
func (k KindTally) rejections() int { return k.Regressed + k.Removed + k.Reverted }

// factorPct is the clamped history factor for a kind, and whether the kind
// has enough decided fixes to move at all.
func factorPct(k KindTally) (int, bool) {
	if k.Decided < MinDecided {
		return 100, false
	}
	f := 100 + StuckBonusPct*k.Stuck - RejectPenaltyPct*k.rejections()
	return min(max(f, MinFactorPct), MaxFactorPct), true
}

// learn is the Learning for one proposal of the given base score, and
// whether it is suppressed. h is never nil here.
func learn(h *History, id, kind string, base int) (Learning, bool) {
	l := Learning{Base: base, Kind: kind}
	if k, ok := h.ByKind(kind); ok {
		l.KindTally = tally(k)
	}
	if f, ok := h.ByID(id); ok {
		l.FixTally = FixTally{Episodes: f.applies(), Rejections: f.Outcomes[OutcomeReverted] + f.Outcomes[OutcomeRemoved]}
	}
	k := l.KindTally
	f, moved := factorPct(k)
	l.FactorPct = f
	switch {
	case !moved:
		l.State = StateThinHistory
		l.Reasons = append(l.Reasons, fmt.Sprintf("%s of this kind; %d are needed before history moves the rank",
			plural(k.Decided, "decided fix", "decided fixes"), MinDecided))
	default:
		l.State = StateNeutral
		if f > 100 {
			l.State = StateBoosted
		} else if f <= DemoteAtPct {
			l.State = StateDemoted
		}
		l.Reasons = append(l.Reasons, "kind "+kind+" "+tallyText(k))
	}
	suppressed := false
	switch r := l.FixTally.Rejections; {
	case r >= RejectLimit:
		suppressed = true
		l.Reasons = append(l.Reasons, fmt.Sprintf("suppressed: this fix was removed or reverted %d times, apply it by ID to override", r))
	case r > 0:
		l.Reasons = append(l.Reasons, fmt.Sprintf("this fix was removed or reverted %s; %d stand it down",
			plural(r, "time", "times"), RejectLimit))
	}
	if strings.HasPrefix(kind, RuleDrafted+":") {
		l.Reasons = append(l.Reasons, h.DraftedLine())
	}
	if kindSuppressed(k) {
		suppressed = true
		l.Reasons = append(l.Reasons, fmt.Sprintf("suppressed: kind %s has %d of %d decided fixes regressed, removed or reverted and none stuck, apply it by ID to override",
			kind, k.rejections(), k.Decided))
	}
	if suppressed {
		l.State = StateSuppressed
	}
	return l, suppressed
}

// kindSuppressed is the kind rule: at least SuppressKindDecided decided
// fixes, none stuck, and at least three quarters of them regressed, removed
// or reverted.
func kindSuppressed(k KindTally) bool {
	return k.Decided >= SuppressKindDecided && k.Stuck == 0 && 4*k.rejections() >= 3*k.Decided
}

// tally is a kind's decided counts as a KindTally.
func tally(k KindHistory) KindTally {
	return KindTally{Stuck: k.Stuck, Holding: k.Holding, Regressed: k.Regressed,
		Removed: k.Removed, Reverted: k.Reverted, Decided: k.Decided}
}

// tallyText is the non-zero decided counts, for example "stuck 1, holding 1
// of 2 decided".
func tallyText(k KindTally) string {
	var parts []string
	for _, c := range []struct {
		name string
		n    int
	}{{"stuck", k.Stuck}, {"holding", k.Holding}, {"regressed", k.Regressed}, {"removed", k.Removed}, {"reverted", k.Reverted}} {
		if c.n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", c.name, c.n))
		}
	}
	return fmt.Sprintf("%s of %d decided", strings.Join(parts, ", "), k.Decided)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Line is the learned line text and HTML print: the state, the factor as a
// multiplier, the base score, and the reasons.
func (l Learning) Line() string {
	return fmt.Sprintf("%s x%s, base %d: %s", l.State, multiplier(l.FactorPct), l.Base, strings.Join(l.Reasons, "; "))
}

// multiplier writes a percent as a short decimal: 150 is 1.5, 25 is 0.25.
func multiplier(pct int) string {
	return strconv.FormatFloat(float64(pct)/100, 'f', -1, 64)
}
