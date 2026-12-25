package failures

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/brianleach/weekly-insights/internal/store"
)

// Moment is one failed call in full, and what happened right after it.
type Moment struct {
	Failure
	// SessionID is the whole ID, where Failure.Session is its first characters.
	SessionID string
	// At is when the call failed, zero when the transcript does not say.
	At time.Time
	// Subject is what the call was about, in full: the command of a Bash call,
	// or the file, URL or pattern of another tool's.
	Subject string
	Error   string
	Next    Next
}

// Next is what followed a failed call: what Claude said, then the tool it
// called. User is set instead when the user wrote before Claude did either.
// All are empty when the transcript ends there.
type Next struct {
	// Interrupted says the user stopped Claude before it did anything more.
	Interrupted bool
	Said        string
	Tool        string
	Subject     string
	User        string
}

// interruptMark starts the user entry Claude Code writes when the user stops
// it. The user did not type it.
const interruptMark = "[Request interrupted by user"

// momentCall is a tool_use block and the message it was part of.
type momentCall struct {
	call
	subject string
	message string
}

// openMoment is a moment and the message that failed.
type openMoment struct {
	Moment
	message string
	said    strings.Builder
}

// Moments reads one transcript and returns, in order, the failed calls keep
// accepts. They are the failures ScanFile returns, classified the same way.
func Moments(path, sessionID string, keep func(Failure) bool) ([]Moment, error) {
	calls := map[string]momentCall{}
	var found []*openMoment
	// Those still waiting for what came next, by isSidechain: what follows in
	// one conversation says nothing about a failure in the other.
	open := map[bool][]*openMoment{}

	err := forEachEntry(path, func(e entry) {
		side, message := isTrue(e.IsSidechain), text(e.Message.ID)
		switch e.Type {
		case "assistant":
			blocks := decodeBlocks(e.Message.Content)
			for _, b := range blocks {
				if b.Type == "tool_use" && b.ID != "" {
					calls[b.ID] = momentCall{call{b.Name, bashCommand(b.Input)}, subject(b), message}
				}
			}
			open[side] = followAssistant(open[side], message, blocks)
		case "user":
			injected := isTrue(e.IsMeta) || isTrue(e.IsCompactSummary) || isTrue(e.Message.IsCompactSummary)
			for _, b := range userBlocks(e.Message.Content) {
				switch {
				case b.Type == "tool_result" && b.IsError:
					c, failed, when := calls[b.ToolUseID], resultText(b), text(e.Timestamp)
					f := newFailure(sessionID, dateOf(when), text(e.Cwd), c.call, failed)
					if !keep(f) {
						continue
					}
					at, _ := time.Parse(time.RFC3339Nano, when)
					m := &openMoment{message: c.message,
						Moment: Moment{Failure: f, SessionID: sessionID, At: at.UTC(), Subject: c.subject, Error: failed}}
					found = append(found, m)
					open[side] = append(open[side], m)
				case b.Type == "text" && !injected && strings.TrimSpace(b.Text) != "":
					open[side] = followUser(open[side], b.Text)
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]Moment, 0, len(found))
	for _, m := range found {
		m.Next.Said = strings.TrimSpace(m.said.String())
		out = append(out, m.Moment)
	}
	return out, nil
}

// followAssistant adds an assistant entry to every open moment it follows and
// returns the moments still open: a tool call closes one. One message is
// written as several entries, so a parallel call of the message that failed is
// not what came next.
func followAssistant(open []*openMoment, message string, blocks []block) []*openMoment {
	var still []*openMoment
	for _, m := range open {
		if message != "" && message == m.message {
			still = append(still, m)
			continue
		}
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				m.said.WriteString(b.Text + "\n")
			}
			if b.Type == "tool_use" {
				m.Next.Tool, m.Next.Subject = b.Name, subject(b)
				break
			}
		}
		if m.Next.Tool == "" {
			still = append(still, m)
		}
	}
	return still
}

// followUser closes the open moments. The user's words are kept only when
// Claude had not answered yet. An interruption is not the user's words, so a
// moment it finds unanswered stays open for them.
func followUser(open []*openMoment, words string) []*openMoment {
	words = strings.TrimSpace(words)
	var still []*openMoment
	for _, m := range open {
		switch {
		case m.said.Len() > 0:
		case strings.HasPrefix(words, interruptMark):
			m.Next.Interrupted = true
			still = append(still, m)
		default:
			m.Next.User = words
		}
	}
	return still
}

// text is a JSON string's value, or "" for anything else.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

func isTrue(raw json.RawMessage) bool { return string(raw) == "true" }

// userBlocks is decodeBlocks, with string content as one text block.
func userBlocks(raw json.RawMessage) []block {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	return decodeBlocks(raw)
}

// subject is what a call was about. File contents and other payloads are left
// out.
func subject(b block) string {
	if isBash(b.Name) {
		return strings.TrimSpace(bashCommand(b.Input))
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(b.Input, &in) != nil {
		return ""
	}
	for _, k := range []string{"file_path", "notebook_path", "path", "url", "pattern", "query"} {
		var s string
		if json.Unmarshal(in[k], &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

// Transcripts finds the transcripts of the session a Failure.Session names, as
// full session IDs and their paths. More than one ID can share its first
// characters.
func Transcripts(p store.Paths, session string) (ids, paths []string) {
	matches, _ := filepath.Glob(filepath.Join(p.Transcripts(), "*", session+"*.jsonl"))
	seen := map[string]bool{}
	for _, m := range matches {
		id := strings.TrimSuffix(filepath.Base(m), ".jsonl")
		// One ID in two directories is one session, read where Collect reads it.
		// Collect reads no session whose ID is not valid.
		if shortID(id) != session || seen[id] || !store.ValidSessionID(id) {
			continue
		}
		seen[id] = true
		ids, paths = append(ids, id), append(paths, m)
	}
	return ids, paths
}
