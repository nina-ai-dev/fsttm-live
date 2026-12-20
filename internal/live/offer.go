package live

import (
	"strings"

	"google.golang.org/genai"
)

// Offered: the tools' declarations that offer admits (nil: all of them, the same slice); a group left with none is left
// out. The declarations are shared, not copied.
func Offered(tools []*genai.Tool, offer func(name string) bool) []*genai.Tool {
	if offer == nil {
		return tools
	}
	var out []*genai.Tool
	for _, t := range tools {
		if t == nil || len(t.FunctionDeclarations) == 0 {
			out = append(out, t)
			continue
		}
		var fs []*genai.FunctionDeclaration
		for _, f := range t.FunctionDeclarations {
			if offer(f.Name) {
				fs = append(fs, f)
			}
		}
		if len(fs) == len(t.FunctionDeclarations) {
			out = append(out, t)
		} else if len(fs) > 0 {
			c := *t
			c.FunctionDeclarations = fs
			out = append(out, &c)
		}
	}
	return out
}

// offeredKey: the names of the functions declared, in order (one session's tool set told from another's).
func offeredKey(tools []*genai.Tool) string {
	var b strings.Builder
	for _, t := range tools {
		if t == nil {
			continue
		}
		for _, f := range t.FunctionDeclarations {
			if f != nil {
				b.WriteString(f.Name)
				b.WriteByte(',')
			}
		}
	}
	return b.String()
}
