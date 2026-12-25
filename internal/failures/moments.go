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
	Said    string
	Tool    string
	Subject string
	User    string
}

// momentCall is a tool_use block and the message it was part of.
type momentCall struct {
	call
	subject string
	message string
}

// openMoment is a moment still waiting for what came next.
type openMoment struct {
	*Moment
	message   string
	sidechain bool
}

// Moments reads one transcript and returns, in order, the failed calls keep
// accepts. They are the failures ScanFile returns, classified the same way.
func Moments(path, sessionID string, keep func(Failure) bool) ([]Moment, error) {
	calls := map[string]momentCall{}
	var found []*Moment
	var open []openMoment

	err := forEachEntry(path, func(e entry) {
		switch e.Type {
		case "assistant":
			blocks := decodeBlocks(e.Message.Content)
			for _, b := range blocks {
				if b.Type == "tool_use" && b.ID != "" {
					calls[b.ID] = momentCall{call{b.Name, bashCommand(b.Input)}, subject(b), e.Message.ID}
				}
			}
			open = followAssistant(open, e, blocks)
		case "user":
			for _, b := range userBlocks(e.Message.Content) {
				switch {
				case b.Type == "tool_result" && b.IsError:
					c, text := calls[b.ToolUseID], resultText(b)
					f := newFailure(sessionID, dateOf(e.Timestamp), e.Cwd, c.call, text)
					if !keep(f) {
						continue
					}
					at, _ := time.Parse(time.RFC3339Nano, e.Timestamp)
					m := &Moment{Failure: f, SessionID: sessionID, At: at.UTC(), Subject: c.subject, Error: text}
					found = append(found, m)
					open = append(open, openMoment{m, c.message, e.IsSidechain})
				case b.Type == "text" && !e.IsMeta && !e.IsCompactSummary && strings.TrimSpace(b.Text) != "":
					open = followUser(open, e, b.Text)
				}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	out := make([]Moment, 0, len(found))
	for _, m := range found {
		out = append(out, *m)
	}
	return out, nil
}

// followAssistant adds an assistant entry to every open moment it follows and
// returns the moments still open: a tool call closes one. One message is
// written as several entries, so a parallel call of the message that failed is
// not what came next, and neither is an entry of another conversation.
func followAssistant(open []openMoment, e entry, blocks []block) []openMoment {
	var still []openMoment
	for _, m := range open {
		if e.IsSidechain != m.sidechain || (e.Message.ID != "" && e.Message.ID == m.message) {
			still = append(still, m)
			continue
		}
		for _, b := range blocks {
			if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
				m.Next.Said = strings.TrimSpace(m.Next.Said + "\n" + b.Text)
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

// followUser closes every open moment of the entry's conversation. The user's
// words are kept only when Claude had not answered yet.
func followUser(open []openMoment, e entry, text string) []openMoment {
	var still []openMoment
	for _, m := range open {
		if e.IsSidechain != m.sidechain {
			still = append(still, m)
			continue
		}
		if m.Next.Said == "" {
			m.Next.User = strings.TrimSpace(text)
		}
	}
	return still
}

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
	if !store.ValidSessionID(session) {
		return nil, nil
	}
	matches, _ := filepath.Glob(filepath.Join(p.Transcripts(), "*", session+"*.jsonl"))
	seen := map[string]bool{}
	for _, m := range matches {
		id := strings.TrimSuffix(filepath.Base(m), ".jsonl")
		// One ID in two directories is one session, read where Collect reads it.
		if shortID(id) != session || seen[id] {
			continue
		}
		seen[id] = true
		ids, paths = append(ids, id), append(paths, m)
	}
	return ids, paths
}
