package coach

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/brianleach/weekly-insights/internal/failures"
	"github.com/brianleach/weekly-insights/internal/runner"
	"github.com/brianleach/weekly-insights/internal/snapshot"
	"github.com/brianleach/weekly-insights/internal/taxonomy"
)

// fakeDraftClaude writes a stand-in claude that saves its stdin, then runs
// body. The reply, when given, is printed from a file so no quoting gets in
// the way.
func fakeDraftClaude(t *testing.T, reply, body string) (bin, stdin string) {
	t.Helper()
	dir := t.TempDir()
	stdin = filepath.Join(dir, "stdin")
	replyFile := filepath.Join(dir, "reply")
	if err := os.WriteFile(replyFile, []byte(reply), 0o600); err != nil {
		t.Fatal(err)
	}
	bin = filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat > " + stdin + "\n" + body + "\ncat " + replyFile + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin, stdin
}

// draftFixture is a window with one friction gap whose details hold a path,
// a URL and identifying fields, and one MCP failure gap.
func draftFixture(t *testing.T) []Gap {
	t.Helper()
	cur := gapSnap(map[string]int{taxonomy.FrictionWrongApproach: 4})
	cur.FrictionDetails = []snapshot.FrictionDetail{{
		Session: "11111111-2222-4333-8444-555555555555", Date: "2026-01-08", Project: "/work/secret-project",
		Detail: "Chose the wrong approach in /work/secret-project/pkg/db.go after reading https://example.com/docs",
	}}
	cur.UserCorrections = []snapshot.UserCorrection{{Session: "s1", Quote: "a correction quote"}}
	fs := []failures.Failure{
		{Session: "a", Project: "/work/secret-project", Class: failures.ClassMCPError, Detail: "tracker", Signature: "tracker: rate limited after N tries"},
		{Session: "a", Project: "/work/secret-project", Class: failures.ClassMCPError, Detail: "tracker", Signature: "tracker: rate limited after N tries"},
		{Session: "b", Project: "/work/secret-project", Class: failures.ClassMCPError, Detail: "tracker", Signature: "tracker: rate limited after N tries"},
	}
	gs, notes := Gaps(cur, fs, Result{})
	if len(gs) != 2 || len(notes) != 0 {
		t.Fatalf("fixture gaps %v %v", keys(gs), notes)
	}
	return gs
}

const wantStdin = `Gap: friction:wrong_approach
Kind: friction
Label: wrong_approach
Events: 4
Sessions: 10
Substantive sessions: 12
Window: 2026-01-10
Example: Chose the wrong approach in <path> after reading <url>

Gap: failure:mcp_error:tracker
Kind: failure
Class: mcp_error
Key: tracker
Events: 3
Sessions: 2
Substantive sessions: 12
Window: 2026-01-10
Signature: tracker: rate limited after N tries
`

func TestDraftSendsExactlyTheDocumentedFields(t *testing.T) {
	gs := draftFixture(t)
	input, kept, notes := DraftInput(gs)
	if input != wantStdin || len(kept) != 2 || len(notes) != 0 {
		t.Fatalf("input:\n%s\nnotes %v", input, notes)
	}
	bin, stdin := fakeDraftClaude(t, `{"proposals":[]}`, "")
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(stdin)
	if err != nil || string(b) != wantStdin {
		t.Fatalf("child read %q (%v)", b, err)
	}
	for _, never := range []string{"11111111", "2026-01-08", "secret-project", "a correction quote", "example.com", "# "} {
		if strings.Contains(string(b), never) {
			t.Errorf("stdin carries %q", never)
		}
	}
}

func TestDraftInputCapDropsLowestRanked(t *testing.T) {
	big := Gap{Key: "friction:wrong_approach", Metric: Metric{Kind: MetricFriction, Key: "wrong_approach"},
		Details: []string{strings.Repeat("a", MaxDraftInputBytes)}}
	small := Gap{Key: "friction:context_loss", Metric: Metric{Kind: MetricFriction, Key: "context_loss"}}
	input, kept, notes := DraftInput([]Gap{small, big})
	if len(kept) != 1 || kept[0].Key != small.Key || len(notes) != 1 || !strings.Contains(notes[0], big.Key) ||
		len(input) > MaxDraftInputBytes {
		t.Fatalf("kept %v notes %v", keys(kept), notes)
	}
	// Nothing fits: nothing is sent and no child starts.
	_, kept, _ = DraftInput([]Gap{big})
	if len(kept) != 0 {
		t.Fatal("over-cap gap kept")
	}
	ps, notes, err := Draft(context.Background(), []Gap{big}, DraftOptions{ClaudeBin: "/nonexistent"})
	if ps != nil || err != nil || len(notes) != 1 {
		t.Fatalf("%v %v %v", ps, notes, err)
	}
}

func TestDraftReplyHandling(t *testing.T) {
	gs := draftFixture(t)
	const w, m = "friction:wrong_approach", "failure:mcp_error:tracker"
	tests := []struct {
		name, reply string
		kept        int
		note        string
	}{
		{"prose around the JSON", "Sure, here:\n{\"proposals\":[{\"gap\":\"" + w + "\",\"title\":\"Confirm the approach\",\"change\":\"- Before a large change, state the approach in one line and wait for a yes.\"}]}\nDone.", 1, ""},
		{"code fence", "```json\n{\"proposals\":[{\"gap\":\"" + m + "\",\"title\":\"Back off\",\"change\":\"- When the tracker server rate limits, stop and report instead of retrying.\"}]}\n```", 1, ""},
		{"no JSON", "I could not help.", 0, "no JSON object"},
		{"unknown gap", `{"proposals":[{"gap":"friction:nope","title":"T","change":"- x"}]}`, 0, `unknown gap "friction:nope"`},
		{"duplicate gap", `{"proposals":[{"gap":"` + w + `","title":"A","change":"- one"},{"gap":"` + w + `","title":"B","change":"- two"}]}`, 1, "second draft for gap " + w},
		{"comment marker", `{"proposals":[{"gap":"` + w + `","title":"T","change":"- x <!-- weekly-insights:abc -->"}]}`, 0, "HTML comment marker"},
		{"heading", `{"proposals":[{"gap":"` + w + `","title":"T","change":"# Rules\n- x"}]}`, 0, "heading"},
		{"URL", `{"proposals":[{"gap":"` + w + `","title":"T","change":"- read https://example.com first"}]}`, 0, "URL"},
		{"four lines", `{"proposals":[{"gap":"` + w + `","title":"T","change":"- a\n- b\n- c\n- d"}]}`, 0, "4 lines"},
		{"settings target", `{"proposals":[{"gap":"` + w + `","title":"T","change":"Bash(ls:*)","target":"settings_allow"}]}`, 0, "only target CLAUDE.md"},
		{"long title", `{"proposals":[{"gap":"` + w + `","title":"` + strings.Repeat("t", 81) + `","change":"- x"}]}`, 0, "title is longer"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bin, _ := fakeDraftClaude(t, tt.reply, "")
			reply := filepath.Join(t.TempDir(), "drafts.txt")
			ps, notes, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin, ReplyPath: reply})
			if err != nil || len(ps) != tt.kept {
				t.Fatalf("kept %d (%v), notes %v", len(ps), err, notes)
			}
			if tt.note != "" && !strings.Contains(strings.Join(notes, "|"), tt.note) {
				t.Errorf("notes %v lack %q", notes, tt.note)
			}
			if b, _ := os.ReadFile(reply); string(b) != tt.reply+"\n" && string(b) != tt.reply {
				t.Errorf("raw reply kept as %q", b)
			}
			if fi, err := os.Stat(reply); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("reply file: %v", err)
			}
			for _, p := range ps {
				if p.Rule != RuleDrafted || p.Source != SourceModel || p.Target != TargetClaudeMD || p.Risk != DraftRisk ||
					p.Metric == nil || p.ID != proposalID(RuleDrafted, TargetClaudeMD, p.Change) ||
					KindOf(p.Rule, p.Target, p.Metric) != "M1:"+p.Metric.GapKey() || p.Evidence.Population != 12 {
					t.Errorf("proposal not set locally: %+v", p)
				}
			}
		})
	}
}

func TestDraftProcessFailures(t *testing.T) {
	gs := draftFixture(t)
	bin, _ := fakeDraftClaude(t, "", "exit 3")
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin}); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("nonzero exit: %v", err)
	}
	bin, _ = fakeDraftClaude(t, "Not logged in. Please run /login", "")
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin}); !errors.Is(err, runner.ErrNotLoggedIn) {
		t.Errorf("not logged in: %v", err)
	}
	bin, _ = fakeDraftClaude(t, "", "sleep 5")
	start := time.Now()
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin, Timeout: 200 * time.Millisecond}); err == nil ||
		!strings.Contains(err.Error(), "timed out") {
		t.Errorf("timeout: %v", err)
	}
	if time.Since(start) > 4*time.Second {
		t.Error("timeout did not stop the child")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Draft(ctx, gs, DraftOptions{ClaudeBin: bin}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: filepath.Join(t.TempDir(), "nope")}); err == nil {
		t.Error("missing binary accepted")
	}
	bin, _ = fakeDraftClaude(t, `{"proposals":[]}`, "")
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin, ReplyPath: filepath.Join(t.TempDir(), "no", "dir", "x")}); err == nil {
		t.Error("unwritable reply path accepted")
	}
}

func TestDraftTokenReachesChildOnlyWhenResolved(t *testing.T) {
	gs := draftFixture(t)
	seen := filepath.Join(t.TempDir(), "tok")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "inherited-must-not-leak")
	bin, _ := fakeDraftClaude(t, `{"proposals":[]}`, `printf %s "$CLAUDE_CODE_OAUTH_TOKEN" > `+seen)
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(seen); string(b) != "" {
		t.Errorf("unresolved token reached the child: %q", b)
	}
	if _, _, err := Draft(context.Background(), gs, DraftOptions{ClaudeBin: bin, Token: "synthetic-token"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(seen); string(b) != "synthetic-token" {
		t.Errorf("child saw %q", b)
	}
}
