package live

import (
	"regexp"
	"strings"
)

// THINKING GIVEN AS THE ANSWER. gpt-oss marks what it only thinks; now and then it leaves the mark out, and its server hands
// the thinking over as the reply ("We need to parse the user request. The user says: …": 2 runs of 3 of one sentence, 2
// January 2027; none of 918 others). It is never said, shown or kept: the model is asked once more in the turn, as for a
// call written as text (written_call.go), else the host's words for a silent mind.
//
// It is known by how it speaks of the person: as "the user", doing something, which she never does to their face; or by a
// beginning that is about answering; or by the marks themselves.
var thinks = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(the|this) user(['’]s (request|message|question|turn)| (request|message|said|says|asks?|asked|wants?|wanted|wrote|didn['’]t|did not|is asking|has asked|presumably|probably|might|may|just)\b)`),
	regexp.MustCompile(`(?i)^(user|they) (says?|said|asks?|asked|wants?)\b.*\b(we|tool|function|respond|answer)\b`),
	regexp.MustCompile(`(?i)^(so )?(we|i) (need to|should|have to|must|can) (now )?(parse|respond|produce|output|(answer|reply) (with|in|briefly|that|as)|call the (tool|function)|use the (tool|function))\b`),
	regexp.MustCompile(`<\|[a-z_]+\|>`),
}

// thinking: the text is what the model thought, not what it answers. Its beginning tells.
func thinking(text string) bool {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 400 {
		text = text[:400]
	}
	for _, r := range thinks {
		if r.MatchString(text) {
			return true
		}
	}
	return false
}

// A TOOL'S RESULT GIVEN AS THE ANSWER. After "Stop the navigation." the same model answered with the result it had been given,
// letter by letter ("Done: … (navigation): {"reason": …}", 2 January 2027). It is known by its record: one that stands in a
// result the model was given, for an answer may have a record of its own.
var record = regexp.MustCompile(`\{\s*"[A-Za-z_][A-Za-z0-9_]*"\s*:`)

// repeats: the text has the beginning of a record that is in a tool's result among msgs.
func repeats(msgs []map[string]any, text string) bool {
	at := record.FindStringIndex(text)
	if at == nil {
		return false
	}
	begins := []rune(text[at[0]:])
	begins = begins[:min(len(begins), 40)]
	for _, m := range msgs {
		if s, _ := m["content"].(string); m["role"] == "tool" && strings.Contains(strings.ReplaceAll(s, `\"`, `"`), string(begins)) {
			return true
		}
	}
	return false
}

// notForAPerson: why the text is nothing to say, and what the model is told when it is asked once more; "" it is an answer.
func notForAPerson(msgs []map[string]any, text string) (why, told string) {
	switch {
	case thinking(text):
		return "thinking", "That was your thinking, and nobody heard it. Call the tool that the person's words ask for, or say only the words the person is to hear."
	case repeats(msgs, text):
		return "record", "That was a tool's result, and nobody heard it. Say in a few plain words what it means for the person."
	}
	return "", ""
}
