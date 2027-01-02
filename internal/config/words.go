package config

import "strings"

// Words are the lines the dialog engine tells the voice model, in the host's own words (dialog.words in the config).
// The engine knows when each is due; what it says is the host's: a product's names (its screen, its music) belong in
// the host's config, not here. An empty field keeps its default (DefaultWords).
type Words struct {
	// Woken: asleep, the person has just called the name to wake it.
	Woken string `yaml:"woken"`
	// Named: awake, the name alone was heard and nothing of it was written.
	Named string `yaml:"named"`
	// Unclear: the person spoke, and the words could not be made out.
	Unclear string `yaml:"unclear"`
	// Continued: the person asked for what was playing to go on; the voice sleeps.
	Continued string `yaml:"continued"`
	// ToolSilent: a tool was called and nothing was said.
	ToolSilent string `yaml:"tool_silent"`
	// ToolQuiet: a reply silent by right (its every call quiet), told to the model with the next turn, so that its
	// empty reply is no example (2026-12-18: after one, the model answered the next two turns by repeating the
	// person's earlier words)
	ToolQuiet string `yaml:"tool_quiet"`
	// ProgramOn, ProgramOff: something plays with its sound (the voice sleeps after each reply), or no longer does.
	ProgramOn  string `yaml:"program_on"`
	ProgramOff string `yaml:"program_off"`
	// Deprecated: StopTail is read by nothing: a stop that the final transcript lost goes to the mind as the words that
	// were heard. Kept so that a host or a config file that sets it still builds and loads.
	StopTail string `yaml:"stop_tail"`
	// ReadAloud, ReadCut, ReadShown: a text the second voice read (ReadAloud + text), cut ({why} is replaced by why it
	// was cut; then the text), or could not read and is shown (ReadShown + text). ReadShownSay: what the voice is
	// asked to say in that last case.
	ReadAloud    string `yaml:"read_aloud"`
	ReadCut      string `yaml:"read_cut"`
	ReadShown    string `yaml:"read_shown"`
	ReadShownSay string `yaml:"read_shown_say"`
	// CutWhy: why a reading was cut, in words, by the engine's reason (barge_in, reply, sleep, stop, newer, error):
	// her voice reads them, and an engine's own name for it was taken for something heard (a host, 2026-12-14: her
	// voice recorded "barge_in, surprises waiting" as what she heard).
	CutWhy map[string]string `yaml:"cut_why"`
	// StopCut: the person's words cut her voice (a stop word, a barge-in) and go on as a turn (dialog.stop_done on):
	// her voice is already stopped, and words that ask only for that leave nothing to do.
	StopCut string `yaml:"stop_cut"`
	// Reported: the heading over what the place's systems reported since the model's last turn, told with its next
	// turn. The default names a home; a host elsewhere (a car) says its own place's word here.
	Reported string `yaml:"reported"`
}

// DefaultWords are the engine's lines when the host gives none.
var DefaultWords = Words{
	Woken:     "(You were asleep; the person has just called your name to wake you. Say in a word or two that you are listening.)\n",
	Named:     "(The person has just called your name. Say in a word or two that you are listening.)\n",
	Unclear:   "(The person spoke to you, but their words could not be made out. Ask them, in a few words, to say it again.)\n",
	Continued: "(The person asked for what was playing to continue: it was resumed, if anything was playing, and you sleep.)",
	// ToolSilent presumes nothing of the call: a refused one was told, by this line, "what you did", and she claimed the
	// deed (2026-12-18: a request said to someone else, refused and left unsaid as its result asked, then "I've turned
	// that down a little bit for you")
	ToolQuiet: "(You rightly said nothing to that turn: your tool's result owed the person nothing. Answer each new turn as it is.)",
	ToolSilent: "(You called a tool but said nothing. Tell the person, in a few words, what became of it, as its result " +
		"says: as done only what it did. If its result says to say nothing, say nothing.)\n",
	ProgramOn: "(The radio or a video is playing with its sound: after each reply you sleep, and the person must say " +
		"your name to speak to you again. While it plays, do not end a reply with a question: say what you did, briefly.)",
	ProgramOff:   "(Nothing plays with its sound any more: the person can answer you without your name again.)",
	ReadAloud:    "You explained to the person, aloud, just now: ",
	ReadCut:      "Your explanation was cut ({why}) and is on the person's screen, not spoken: ",
	ReadShown:    "Your explanation, shown on the person's screen, not spoken: ",
	ReadShownSay: "(Your explanation is on the person's screen; it could not be spoken. Say only, in a few words: \"It's on the screen.\")\n",
	CutWhy: map[string]string{"barge_in": "the person spoke over it", "reply": "your own reply came first",
		"sleep": "you went to sleep", "stop": "the person stopped it", "newer": "a newer explanation came",
		"error": "it could not be read aloud"},
	// the car, 2026-12-30: "Okay, stop." went on as a turn, and her mind called a tool to stop a sound
	StopCut: "(Your voice is already stopped: the person's words cut you off. If they ask only for that, nothing is " +
		"left to do: use no tool, and say at most \"Okay.\")\n",
	Reported: "HOME (reported by the home's systems since your last turn; for you, not to announce):",
}

// Or: w with each empty field taken from d.
func (w Words) Or(d Words) Words {
	pick := func(s, def string) string {
		if strings.TrimSpace(s) == "" {
			return def
		}
		return s
	}
	return Words{
		Woken: pick(w.Woken, d.Woken), Named: pick(w.Named, d.Named), Unclear: pick(w.Unclear, d.Unclear),
		Continued: pick(w.Continued, d.Continued), ToolSilent: pick(w.ToolSilent, d.ToolSilent), ToolQuiet: pick(w.ToolQuiet, d.ToolQuiet),
		ProgramOn: pick(w.ProgramOn, d.ProgramOn), ProgramOff: pick(w.ProgramOff, d.ProgramOff),
		StopTail: w.StopTail, ReadAloud: pick(w.ReadAloud, d.ReadAloud),
		ReadCut: pick(w.ReadCut, d.ReadCut), ReadShown: pick(w.ReadShown, d.ReadShown),
		ReadShownSay: pick(w.ReadShownSay, d.ReadShownSay), CutWhy: w.CutWhy, Reported: pick(w.Reported, d.Reported),
		StopCut: pick(w.StopCut, d.StopCut),
	}
}

// Cut is ReadCut with its {why} filled in: the reason's words (CutWhy, its own and then the defaults', by the reason's
// name before any ": detail"), never the engine's name for it.
func (w Words) Cut(why string) string {
	name, _, _ := strings.Cut(why, ":")
	words, ok := w.CutWhy[name]
	if !ok {
		words, ok = DefaultWords.CutWhy[name]
	}
	if !ok {
		words = "it was stopped"
	}
	return strings.ReplaceAll(w.ReadCut, "{why}", words)
}
