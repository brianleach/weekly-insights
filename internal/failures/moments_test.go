package failures

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/brianleach/weekly-insights/internal/store"
)

func all(Failure) bool { return true }

// said writes an entry with one text block; extra are fields of the entry.
func said(role, message, text string, extra map[string]any) string {
	e := map[string]any{"type": role, "message": map[string]any{"id": message,
		"content": []any{map[string]any{"type": "text", "text": text}}}}
	for k, v := range extra {
		e[k] = v
	}
	b, _ := json.Marshal(e)
	return string(b)
}

// ran is toolUse as part of a named message; extra are fields of the entry.
func ran(message, id, name, input string, extra map[string]any) string {
	e := map[string]any{"type": "assistant", "message": map[string]any{"id": message,
		"content": []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": json.RawMessage(input)}}}}
	for k, v := range extra {
		e[k] = v
	}
	b, _ := json.Marshal(e)
	return string(b)
}

func moments(t *testing.T, lines ...string) []Moment {
	t.Helper()
	ms, err := Moments(writeTranscript(t, lines...), "abcdefgh-1234", all)
	if err != nil {
		t.Fatalf("Moments: %v", err)
	}
	return ms
}

// TestMomentsAreScanFilesFailures reads one transcript both ways: coach show
// must never show another set of failures than the coach counted.
func TestMomentsAreScanFilesFailures(t *testing.T) {
	lines := []string{
		toolUse("a", "Bash", "cd /work && git status"), toolResult("a", denialText, true),
		toolUse("b", "Bash", "ls"), toolResult("b", "fine", false),
		toolUse("c", "Bash", strings.Repeat("x", 200)), blockResult("c", "ls: x: No such file or directory"),
		toolResult("nobody", "<tool_use_error>File has not been read yet</tool_use_error>", true),
		"{half a li",
		toolUse("", "Bash", "ls"), toolResult("", "a call without an ID is nobody's", true),
	}
	want := scan(t, lines...)
	var got []Failure
	for _, m := range moments(t, lines...) {
		m.Date, m.Project = "2026-09-10", "/p" // Moments takes these from the entry
		got = append(got, m.Failure)
	}
	if len(want) != 4 || !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestMomentsKeepsTheWholeCommandAndTheEntrysOwnFacts(t *testing.T) {
	command := "echo " + strings.Repeat("long ", 60) + "\nls missing"
	in, _ := json.Marshal(map[string]string{"command": command})
	ms := moments(t, ran("m1", "a", "Bash", string(in), nil),
		`{"type":"user","timestamp":"2026-01-08T12:30:00.5+02:00","cwd":"/work/app","message":{"content":[{"type":"tool_result","tool_use_id":"a","is_error":true,"content":"no"}]}}`,
		toolUse("b", "Bash", "ls"), toolResult("b", "no", true))
	if len(ms) != 2 || ms[0].Subject != command || ms[0].Error != "no" || ms[0].Project != "/work/app" ||
		ms[0].SessionID != "abcdefgh-1234" || ms[0].Session != "abcdefgh" {
		t.Fatalf("%+v", ms)
	}
	if got := ms[0].At.Format("2006-01-02 15:04 MST"); got != "2026-01-08 10:30 UTC" {
		t.Errorf("at %s", got)
	}
	if !ms[1].At.IsZero() {
		t.Errorf("an entry without a time has %v", ms[1].At)
	}
}

func TestMomentsNext(t *testing.T) {
	side := map[string]any{"isSidechain": true}
	fail := []string{ran("m1", "a", "Edit", `{"file_path":"/work/a.go","new_string":"SECRET BODY"}`, nil), toolResult("a", "no", true)}
	for name, c := range map[string]struct {
		after []string
		want  Next
	}{
		"said then ran": {[]string{said("assistant", "m2", "Reading it.", nil), said("assistant", "m2", "One moment.", nil),
			ran("m2", "b", "Read", `{"file_path":"/work/a.go"}`, nil), ran("m3", "c", "Bash", `{"command":"ls"}`, nil)},
			Next{Said: "Reading it.\nOne moment.", Tool: "Read", Subject: "/work/a.go"}},
		"a parallel call of the same message is not next": {[]string{ran("m1", "b", "Bash", `{"command":"ls"}`, nil),
			ran("m2", "c", "Bash", `{"command":"pwd"}`, nil)}, Next{Tool: "Bash", Subject: "pwd"}},
		"entries without message IDs still follow": {[]string{toolUse("b", "Bash", "pwd")}, Next{Tool: "Bash", Subject: "pwd"}},
		"another conversation is not next": {[]string{said("user", "", "agent task", side), ran("m2", "b", "Bash", `{"command":"ls"}`, side),
			ran("m3", "c", "Bash", `{"command":"pwd"}`, nil)}, Next{Tool: "Bash", Subject: "pwd"}},
		"the user first": {[]string{`{"type":"user","message":{"content":"Stop."}}`, ran("m2", "b", "Bash", `{"command":"ls"}`, nil)}, Next{User: "Stop."}},
		"injected text is not the user": {[]string{said("user", "", "reminder", map[string]any{"isMeta": true}),
			said("user", "", "summary", map[string]any{"isCompactSummary": true}), ran("m2", "b", "Bash", `{"command":"ls"}`, nil)},
			Next{Tool: "Bash", Subject: "ls"}},
		"a summary marked on the message is not the user": {[]string{`{"type":"user","message":{"isCompactSummary":true,"content":"summary"}}`,
			ran("m2", "b", "Bash", `{"command":"ls"}`, nil)}, Next{Tool: "Bash", Subject: "ls"}},
		"another agent is not the user": {[]string{said("user", "", `<teammate-message teammate_id="lead">Stop.</teammate-message>`, nil),
			ran("m2", "b", "Bash", `{"command":"ls"}`, nil)}, Next{Tool: "Bash", Subject: "ls"}},
		"a slash command is the user": {[]string{said("user", "", "<command-name>/clear</command-name>", nil)}, Next{User: "/clear"}},
		"an interruption, then the user": {[]string{said("user", "", "[Request interrupted by user for tool use]", nil),
			said("user", "", "Use make.", nil), ran("m2", "b", "Bash", `{"command":"ls"}`, nil)}, Next{Interrupted: true, User: "Use make."}},
		"an interruption after Claude spoke": {[]string{said("assistant", "m2", "Trying again.", nil),
			said("user", "", "[Request interrupted by user]", nil)}, Next{Said: "Trying again."}},
		"blank text is not an answer":       {[]string{said("assistant", "m2", " \n", nil), said("user", "", " Stop.\n", nil)}, Next{User: "Stop."}},
		"an empty field is not the subject": {[]string{ran("m2", "b", "Grep", `{"path":"","pattern":"TODO"}`, nil)}, Next{Tool: "Grep", Subject: "TODO"}},
		"an empty user entry is not a turn": {[]string{said("user", "", " ", nil), ran("m2", "b", "Bash", `{"command":"ls"}`, nil)},
			Next{Tool: "Bash", Subject: "ls"}},
		"the first of several calls in one entry": {[]string{`{"type":"assistant","message":{"id":"m2","content":[{"type":"tool_use","id":"b","name":"Bash","input":{"command":"ls"}},{"type":"tool_use","id":"c","name":"Bash","input":{"command":"pwd"}}]}}`},
			Next{Tool: "Bash", Subject: "ls"}},
		"the turn ended": {[]string{said("assistant", "m2", "I give up.", nil), said("user", "", "Why?", nil),
			ran("m3", "b", "Bash", `{"command":"ls"}`, nil)}, Next{Said: "I give up."}},
		"the transcript ends": {nil, Next{}},
	} {
		t.Run(name, func(t *testing.T) {
			ms := moments(t, append(append([]string{}, fail...), c.after...)...)
			if len(ms) != 1 || ms[0].Next != c.want {
				t.Errorf("got %+v, want %+v", ms, c.want)
			}
			if ms[0].Subject != "/work/a.go" {
				t.Errorf("subject %q", ms[0].Subject)
			}
		})
	}
}

// Older transcripts name no message, on either side of the failure.
func TestMomentsNextWithoutMessageIDs(t *testing.T) {
	ms := moments(t, toolUse("a", "Bash", "ls x"), toolResult("a", "no", true), toolUse("b", "Bash", "ls"))
	if len(ms) != 1 || ms[0].Next != (Next{Tool: "Bash", Subject: "ls"}) {
		t.Errorf("%+v", ms)
	}
}

// TestScanFileCountsALineWithAnOddField pins the coach's counts: a field only
// Moments reads must not drop a line, whatever its type.
func TestScanFileCountsALineWithAnOddField(t *testing.T) {
	const result = `"type":"user","message":{%s"content":[{"type":"tool_result","tool_use_id":"a","is_error":true,"content":"no"}]}`
	var lines []string
	for _, field := range []string{`"timestamp":123,`, `"cwd":["/w"],`, `"isSidechain":"yes",`, `"isMeta":1,`, `"isCompactSummary":{},`} {
		lines = append(lines, "{"+field+fmt.Sprintf(result, "")+"}")
	}
	for _, field := range []string{`"id":7,`, `"isCompactSummary":"no",`} {
		lines = append(lines, "{"+fmt.Sprintf(result, field)+"}")
	}
	for _, line := range lines {
		if n, m := len(scan(t, toolUse("a", "Bash", "ls"), line)), len(moments(t, toolUse("a", "Bash", "ls"), line)); n != 1 || m != 1 {
			t.Errorf("%d failures, %d moments: %s", n, m, line)
		}
	}
}

func TestTranscripts(t *testing.T) {
	p := store.Paths{ClaudeHome: t.TempDir()}
	for _, f := range []string{"-a/abcdefgh-1.jsonl", "-b/abcdefgh-1.jsonl", "-b/abcdefgh-2.jsonl", "-a/short.jsonl", "-a/shorter.jsonl", "-b/abcdefgh-\x1b[2J.jsonl"} {
		path := filepath.Join(p.Transcripts(), f)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for session, want := range map[string][]string{
		"abcdefgh": {"abcdefgh-1", "abcdefgh-2"},
		"short":    {"short"},
		"gone":     nil,
		"*":        nil,
		"../-a/s":  nil,
	} {
		ids, paths := Transcripts(p, session)
		if !reflect.DeepEqual(ids, want) || len(paths) != len(want) {
			t.Errorf("%s: %v %v, want %v", session, ids, paths, want)
		}
	}
	if _, paths := Transcripts(p, "abcdefgh"); paths[0] != p.TranscriptPath("abcdefgh-1") {
		t.Errorf("read %s, but the coach counts %s", paths[0], p.TranscriptPath("abcdefgh-1"))
	}
	// A name with glob syntax would match itself, so only the ID check stops it.
	if err := os.WriteFile(filepath.Join(p.Transcripts(), "-a", "[x].jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Transcripts(), "-a", "*.jsonl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if ids, _ := Transcripts(p, "*"); ids != nil {
		t.Errorf("a glob as a session ID found %v", ids)
	}
}
