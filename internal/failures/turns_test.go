package failures

import (
	"reflect"
	"strings"
	"testing"
)

func turns(t *testing.T, lines ...string) []Turn {
	t.Helper()
	ts, err := Turns(writeTranscript(t, lines...))
	if err != nil {
		t.Fatalf("Turns: %v", err)
	}
	return ts
}

func wordsOf(ts []Turn) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Words)
	}
	return out
}

// TestTurnsKeepsOnlyTheUsersWords gives each kind of entry that is not the
// user's words a text of its own.
func TestTurnsKeepsOnlyTheUsersWords(t *testing.T) {
	for name, line := range map[string]string{
		"a tool result":          toolResult("a", "not mine", true),
		"injected text":          said("user", "", "not mine", map[string]any{"isMeta": true}),
		"a summary":              said("user", "", "not mine", map[string]any{"isCompactSummary": true}),
		"a summary by message":   `{"type":"user","message":{"isCompactSummary":true,"content":"not mine"}}`,
		"a subagent's task":      said("user", "", "not mine", map[string]any{"isSidechain": true}),
		"a reminder":             said("user", "", "<system-reminder>\nnot mine\n</system-reminder>", nil),
		"a tag with attributes":  said("user", "", `<ide_selection file="a">not mine</ide_selection>`, nil),
		"command output":         said("user", "", "<local-command-stdout>not mine</local-command-stdout>", nil),
		"another agent":          said("user", "", "<teammate-message teammate_id=\"lead\">\nnot mine\n</teammate-message>", nil),
		"a command's label":      said("user", "", "<command-message>not mine</command-message>", nil),
		"an interruption":        said("user", "", "[Request interrupted by user for tool use]", nil),
		"what Claude said":       said("assistant", "m", "not mine", nil),
		"an entry of no content": `{"type":"user","message":{}}`,
	} {
		if got := wordsOf(turns(t, said("user", "", "Mine.", nil), line)); !reflect.DeepEqual(got, []string{"Mine."}) {
			t.Errorf("%s: %q", name, got)
		}
	}
	got := turns(t, said("user", "", "<system-reminder>one</system-reminder>Use tabs.\nAlways.<system-reminder>two</system-reminder>", nil),
		`{"type":"user","timestamp":"2026-01-08T12:30:00+02:00","message":{"content":"<command-args>no, the other one</command-args>"}}`,
		`{"type":"user","message":{"content":[{"type":"text","text":"[Request interrupted by user] Wait."},{"type":"text","text":"Look."}]}}`)
	if want := []string{"Use tabs.\nAlways.", "no, the other one", "Wait.\nLook."}; !reflect.DeepEqual(wordsOf(got), want) {
		t.Errorf("got  %q\nwant %q", wordsOf(got), want)
	}
	if at := got[1].At.Format("2006-01-02 15:04 MST"); at != "2026-01-08 10:30 UTC" || !got[0].At.IsZero() {
		t.Errorf("times %s, %v", at, got[0].At)
	}
}

func TestTurnsPrintsASlashCommandAsTyped(t *testing.T) {
	for want, text := range map[string]string{
		"/review the other\nfile":   "<command-message>review is running</command-message>\n<command-name>/review</command-name>\n<command-args>the other\nfile</command-args>",
		"/clear":                    "<command-name>/clear</command-name>\n            <command-message>clear</command-message>\n            <command-args></command-args>",
		"/review it\nAnd be brief.": "<command-name>/review</command-name><command-args>it</command-args>\nAnd be brief.",
	} {
		if got := wordsOf(turns(t, said("user", "", text, nil))); !reflect.DeepEqual(got, []string{want}) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestTurnsBefore(t *testing.T) {
	long := "echo " + strings.Repeat("long ", 100) + "end"
	ts := turns(t, said("user", "", "Build it.", nil),
		said("assistant", "m1", "Building.", nil), said("assistant", "m1", " \n", nil), ran("m1", "a", "Bash", `{"command":"`+long+`"}`, nil), toolResult("a", "ok", false),
		said("assistant", "s1", "a subagent speaks", map[string]any{"isSidechain": true}),
		said("user", "", "a reminder", map[string]any{"isMeta": true}),
		ran("m2", "b", "Edit", `{"file_path":"/work/a.go"}`, nil),
		said("user", "", "[Request interrupted by user]", nil), said("user", "", "Not that one.", nil),
		`{"type":"assistant","message":{"content":[{"type":"thinking","text":""}]}}`,
		said("user", "", "The other one.", nil),
		said("assistant", "m3", "Sorry.", nil), said("user", "", "Fine.", nil))
	if len(ts) != 4 || len(ts[0].Before) != 0 || ts[0].Interrupted {
		t.Fatalf("%+v", ts)
	}
	want := []Step{{Said: "Building."}, {Tool: "Bash", Subject: long}, {Tool: "Edit", Subject: "/work/a.go"}}
	// The second message in a row still follows what Claude did.
	for _, i := range []int{1, 2} {
		if !reflect.DeepEqual(ts[i].Before, want) || !ts[i].Interrupted {
			t.Errorf("turn %d: %+v", i, ts[i])
		}
	}
	if !reflect.DeepEqual(ts[3].Before, []Step{{Said: "Sorry."}}) || ts[3].Interrupted {
		t.Errorf("the last turn: %+v", ts[3])
	}
}

func TestTurnsUnreadable(t *testing.T) {
	// A directory opens but cannot be read.
	dir := t.TempDir()
	if ts, err := Turns(dir); err == nil || ts != nil {
		t.Errorf("%v, %v", ts, err)
	}
}
