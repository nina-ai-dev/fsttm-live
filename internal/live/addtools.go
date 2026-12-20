package live

import (
	"maps"

	"google.golang.org/genai"
)

// Tools added while she runs (a plugin installed or turned on: its reads, nina-live pluginreads.go): declared from the
// next session on, as a tool set that changed is (Offer): the voice's session is replaced between turns and resumed
// with its handle, so the conversation goes on; never in the middle of a turn. A name she has already is replaced by
// the new declaration and function. Before this, her host started her again to declare them (the user, 2026-12-20:
// "for Android build, all plugins are restarting").

// withTools: tools and funcs with decls and fns added, as new values (the ones in use are never written).
func withTools(tools []*genai.Tool, funcs map[string]ToolFunc, decls []*genai.FunctionDeclaration, fns map[string]ToolFunc) ([]*genai.Tool, map[string]ToolFunc) {
	added := map[string]bool{}
	for _, d := range decls {
		added[d.Name] = true
	}
	var out []*genai.Tool
	for _, t := range tools {
		var keep []*genai.FunctionDeclaration
		for _, d := range t.FunctionDeclarations {
			if !added[d.Name] {
				keep = append(keep, d)
			}
		}
		if len(keep) == len(t.FunctionDeclarations) {
			out = append(out, t)
		} else if len(keep) > 0 {
			c := *t
			c.FunctionDeclarations = keep
			out = append(out, &c)
		}
	}
	if len(decls) > 0 {
		out = append(out, &genai.Tool{FunctionDeclarations: decls})
	}
	f := maps.Clone(funcs)
	if f == nil {
		f = map[string]ToolFunc{}
	}
	maps.Copy(f, fns)
	return out, f
}

// AddTools declares tools to her voice from its next turn on (the session replaced between turns, resumed).
func (v *Voice) AddTools(decls []*genai.FunctionDeclaration, fns map[string]ToolFunc) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.fmu.Lock()
	v.Tools, v.Funcs = withTools(v.Tools, v.Funcs, decls, fns)
	v.fmu.Unlock()
	v.goAway = true
}

func (v *Voice) fn(name string) ToolFunc {
	v.fmu.RLock()
	defer v.fmu.RUnlock()
	return v.Funcs[name]
}

// AddTools gives the text mind tools from its next turn on.
func (m *TextMind) AddTools(decls []*genai.FunctionDeclaration, fns map[string]ToolFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fmu.Lock()
	m.Tools, m.Funcs = withTools(m.Tools, m.Funcs, decls, fns)
	m.fmu.Unlock()
}

func (m *TextMind) fn(name string) ToolFunc {
	m.fmu.RLock()
	defer m.fmu.RUnlock()
	return m.Funcs[name]
}
