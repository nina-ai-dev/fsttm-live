package live

import "testing"

// claudia's retest of T5 (2 Jan 2027), unseen by the helper: an ordinary answer is said whatever words or marks it holds,
// in English, German and Romanian; only what is written for a machine is held back.

func TestContractT5OrdinaryAnswersAreSaid(t *testing.T) {
	for _, model := range []string{"gpt-oss:20b", "gemini-3.5-flash-lite"} {
		for name, s := range map[string]string{
			"en the user said, inside":   "Ada's note reads: the user said the heating was fine, so I left it.",
			"de der Nutzer sagte":        "In Adas Nachricht steht: Der Nutzer sagte, das Tor sei offen.",
			"ro utilizatorul a spus":     "În mesajul Adei scrie: utilizatorul a spus că poarta e deschisă.",
			"en a footnote first":        "[1] The museum opens at nine, the first result says.",
			"de a footnote first":        "[1] Das Museum öffnet um neun, sagt das erste Ergebnis.",
			"ro a footnote first":        "[1] Muzeul se deschide la nouă, spune primul rezultat.",
			"en names in brackets":       "[Ada, Tom] are both coming at six.",
			"en a parenthesis and more":  "(By the way) the roof is closed.",
			"de eine Klammer und mehr":   "(Übrigens) das Dach ist zu.",
			"ro o paranteză și mai mult": "(Apropo) plafonul e închis.",
			"en json inside prose":       `The log shows {"door":"open"} for the rear door.`,
			"en a tool named in prose":   "I can use hvac_fan to lower the fan, if you like.",
		} {
			t.Run(model+"/"+name, func(t *testing.T) {
				m, out, _, called, _ := writingMind(t, s)
				m.Model = model
				said, wordless := turnOf(t, m, out)
				if said != s+"|" || wordless || len(*called) != 0 {
					t.Errorf("said %q wordless %v called %v", said, wordless, *called)
				}
			})
		}
	}
}

// What one model lets slip is that model's alone: another model's answer that opens the same way is said.
func TestContractT5AnotherModelsOpeningIsSaid(t *testing.T) {
	for name, s := range map[string]string{
		"en":      "User asks are answered within a day, the garage writes.",
		"en okay": "Okay, the user guide says the seat folds forward.",
	} {
		t.Run(name, func(t *testing.T) {
			m, out, _, _, _ := writingMind(t, s)
			m.Model = "gemini-3.5-flash-lite"
			if said, _ := turnOf(t, m, out); said != s+"|" {
				t.Errorf("said %q", said)
			}
		})
	}
}

// The control: what is written for a machine is never said, in any model.
func TestContractT5ControlMachineRepliesAreNotSaid(t *testing.T) {
	for _, model := range []string{"gpt-oss:20b", "gemini-3.5-flash-lite"} {
		for name, answers := range map[string][]string{
			"json alone, twice":    {`{"note":"nothing to say"}`, `{"note":"nothing to say"}`},
			"one parenthesis":      {"(quiet)", "(quiet)"},
			"a fence alone, twice": {"```\nok\n```", "```\nok\n```"},
		} {
			t.Run(model+"/"+name, func(t *testing.T) {
				m, out, _, _, _ := writingMind(t, answers...)
				m.Model = model
				if said, _ := turnOf(t, m, out); said != "" {
					t.Errorf("said %q", said)
				}
			})
		}
	}
}
