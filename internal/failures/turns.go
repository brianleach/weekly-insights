package failures

import (
	"regexp"
	"strings"
	"time"
)

// Turn is something the user wrote, and what Claude did right before it.
type Turn struct {
	// At is when the user wrote it, zero when the transcript does not say.
	At time.Time
	// Words is all the user wrote in this turn.
	Words string
	// Before is everything Claude said and ran since the user last wrote, in
	// order. It is empty when Claude had done nothing yet.
	Before []Step
	// Interrupted says the user stopped Claude before writing this.
	Interrupted bool
}

// Step is one thing Claude did: said something, or called a tool when Said is
// empty.
type Step struct {
	Said string
	Tool string
	// Subject is what the call was about, in full, as in Moment.
	Subject string
}

// injectedText matches what Claude Code writes into a user entry around the
// user's own words. The arguments of a slash command are the user's.
var injectedText = func() *regexp.Regexp {
	var alts []string
	for _, tag := range []string{"system-reminder", "local-command-caveat", "local-command-stdout", "local-command-stderr",
		"bash-stdout", "bash-stderr", "task-notification", "teammate-message", "ide_opened_file", "ide_selection"} {
		alts = append(alts, "<"+tag+"(?:\\s[^>]*)?>.*?</"+tag+">")
	}
	return regexp.MustCompile("(?s)" + strings.Join(alts, "|"))
}()

// commandTag matches the tags a slash command is stored in.
var commandTag = regexp.MustCompile(`(?s)<command-(message|name|args)>(.*?)</command-(?:message|name|args)>`)

// ownWords is what the user wrote in a text block, a slash command as it was
// typed. It is empty when none of the text is theirs.
func ownWords(text string) string {
	text = injectedText.ReplaceAllString(text, "")
	parts := map[string]string{}
	for _, m := range commandTag.FindAllStringSubmatch(text, -1) {
		parts[m[1]] = strings.TrimSpace(m[2])
	}
	rest := strings.TrimSpace(commandTag.ReplaceAllString(text, ""))
	command := strings.TrimSpace(parts["name"] + " " + parts["args"])
	return strings.TrimSpace(command + "\n" + rest)
}

// Turns reads one transcript and returns every turn of the user's own words,
// in order. Tool results, injected text, compaction summaries and the
// conversations of subagents are not the user's words.
func Turns(path string) ([]Turn, error) {
	var out []Turn
	var before []Step
	interrupted, answered := false, false

	err := forEachEntry(path, func(e entry) {
		if isTrue(e.IsSidechain) {
			return
		}
		switch e.Type {
		case "assistant":
			steps := stepsOf(e)
			if len(steps) == 0 {
				return
			}
			// Kept until Claude acts again, so that a second message in a row
			// still has the turn it follows.
			if answered {
				before, interrupted, answered = nil, false, false
			}
			before = append(before, steps...)
		case "user":
			if isInjected(e) {
				return
			}
			var words []string
			for _, b := range userBlocks(e.Message.Content) {
				if b.Type != "text" {
					continue
				}
				w := ownWords(b.Text)
				if strings.HasPrefix(w, interruptMark) {
					interrupted = true
					_, w, _ = strings.Cut(w, "]")
					w = strings.TrimSpace(w)
				}
				if w != "" {
					words = append(words, w)
				}
			}
			if len(words) == 0 {
				return
			}
			at, _ := time.Parse(time.RFC3339Nano, text(e.Timestamp))
			out = append(out, Turn{At: at.UTC(), Words: strings.Join(words, "\n"), Before: before, Interrupted: interrupted})
			answered = true
		}
	})
	return out, err
}

// stepsOf is what one assistant entry said and called.
func stepsOf(e entry) []Step {
	var out []Step
	for _, b := range decodeBlocks(e.Message.Content) {
		switch {
		case b.Type == "text" && strings.TrimSpace(b.Text) != "":
			out = append(out, Step{Said: strings.TrimSpace(b.Text)})
		case b.Type == "tool_use":
			out = append(out, Step{Tool: b.Name, Subject: subject(b)})
		}
	}
	return out
}

// isInjected says whether Claude Code wrote a whole user entry itself.
func isInjected(e entry) bool {
	return isTrue(e.IsMeta) || isTrue(e.IsCompactSummary) || isTrue(e.Message.IsCompactSummary)
}
