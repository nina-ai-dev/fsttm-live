package live

import (
	"embed"
	"path"
	"strings"
)

// What one model lets slip into its answers is that model's fault and stands in that model's profile, a data file:
// profiles/NAME.txt is chosen where the configured model's name (after any "/") begins with NAME. Each line is an
// opening of a reply that is the model's thinking. The openings are matched at the reply's beginning alone, and for that
// model alone.
//
//go:embed profiles/*.txt
var profiles embed.FS

// profileThinking: the text opens as this model's thinking does.
func profileThinking(model, text string) bool {
	name := strings.ToLower(path.Base(model))
	files, _ := profiles.ReadDir("profiles")
	for _, f := range files {
		if !strings.HasPrefix(name, strings.TrimSuffix(f.Name(), ".txt")) {
			continue
		}
		data, _ := profiles.ReadFile("profiles/" + f.Name())
		text = strings.ToLower(strings.Join(strings.Fields(text[:min(len(text), 200)]), " "))
		for _, opening := range strings.Split(string(data), "\n") {
			if opening = strings.TrimSpace(opening); opening != "" && !strings.HasPrefix(opening, "#") && strings.HasPrefix(text, opening) {
				return true
			}
		}
	}
	return false
}
