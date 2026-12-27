package main

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/brianleach/weekly-insights/internal/coach"
)

// TestGlobalCheckIsAsBefore: sessions of a saved week are gone, for a global
// fix and for a global line. Their check reads the saved weeks as it always
// did, and has no word for a gap.
func TestGlobalCheckIsAsBefore(t *testing.T) {
	text := func(v coach.Verdict) string {
		j, _ := json.Marshal(v.Incomplete)
		return fmt.Sprintf("%s|%s|%s|%s", v.Outcome, v.Reason, afterCell(t, v), j)
	}
	for _, c := range []struct {
		from, to int
		want     string
	}{
		{11, 14, `unmeasurable|window 2026-01-24: 6 of 10 transcripts read|0|[{"window":"2026-01-24","of":"transcripts","read":6,"expected":10}]`},
		{15, 18, `regressed|6 to 12, 6 of 10 transcripts read|12|[{"window":"2026-01-24","of":"transcripts","read":6,"expected":10}]`},
		{11, 20, `unmeasurable|window 2026-01-24: 0 of 10 transcripts read|-|[{"window":"2026-01-24","of":"transcripts","read":0,"expected":10}]`},
	} {
		h, _, _ := lostHome(t, true, 4)
		h.lose(c.from, c.to, true)
		if got := text(h.checkScope("", projectNow)); got != c.want {
			t.Errorf("fix, %d to %d gone: %s\nwant %s", c.from, c.to, got, c.want)
		}

		h, opt, _ := ownHome(t, true, 4)
		if out, err := h.track(opt, "2026-01-11"); err != nil {
			t.Fatalf("%s%v", out, err)
		}
		h.lose(c.from, c.to, true)
		vs := h.own(opt)
		if len(vs) != 1 {
			t.Fatalf("%+v", vs)
		}
		if got := text(vs[0]); got != c.want {
			t.Errorf("line, %d to %d gone: %s\nwant %s", c.from, c.to, got, c.want)
		}
	}
}
