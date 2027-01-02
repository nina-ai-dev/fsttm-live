package live

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/genai"
)

// TextMind is a mind without a voice: an OpenAI-compatible chat model (OpenRouter's DeepSeek Flash, …) given
// her text turns and her tools (the same declarations as the Live voice's). It says text only (MindSaid),
// no audio: for a headless Nina in the SITL (2026-11-27, the user: Gemini's free tier throttles runs of
// many scenarios; DeepSeek Flash through OpenRouter instead). It keeps the conversation itself (the Live API
// keeps it server side) and the silent context lines ahead of each turn, as Voice does.
type TextMind struct {
	URL   string // the chat completions endpoint (https://openrouter.ai/api/v1/chat/completions)
	Model string
	// Fallbacks: the models tried in order, for that call, when the one before is busy or out of quota
	// (HTTP 429, 5xx: Gemini's "high demand", a free tier's rate): google:gemini-3.8-flash,gemini-3.7-flash
	// (2026-11-28, the user: the acceptance on Gemini Flash with fallbacks on other Gemini models)
	Fallbacks []string
	KeyFile   string // the key's file: a bare key, or KEY=… lines (OPENROUTER_API_KEY)
	Effort    string // reasoning_effort, sent only when set (models.mind_effort)
	System    string
	Tools     []*genai.Tool
	Funcs     map[string]ToolFunc
	Offer     func(name string) bool // as Voice's: asked at each call (a text mind has no session to wait for)
	Reported  string                 // as Voice's
	Out       chan<- MindEvent
	Log       func(string, map[string]any)

	mu        sync.Mutex
	fmu       sync.RWMutex // Tools and Funcs, as AddTools replaces them while she runs (taken after mu, never before it)
	key       string
	connected bool
	net       redial                                                            // its server was not dialled: not connected until a dial goes through again (Connect, a try)
	dial      func(ctx context.Context, network, addr string) (net.Conn, error) // a test's stand-in for the network
	hc        *http.Client
	nextID    int
	history   []map[string]any
	ctxq      []ctxLine
	cancelled map[int]bool
	activity  map[int]*textTurn
	setup     string // the setup logged last (voice_setup, setup_sizes.go)
	writtenN  int    // the written calls that were taken, for their ids (written_call.go)
}

type textTurn struct {
	toolActivity
	cancel  context.CancelFunc
	history []map[string]any
}

// DialWait: how long her server is dialled. A server on the network answers a dial at once; with the network lost
// (a car in a tunnel, a modem with no signal: packets vanish) the dial would wait 30 s, long after her reply ended in
// silence (2 January 2027, a test guest with its way out dropped: 10 s, no word). So her "I can't think" comes in time,
// and her status says why. A turn's answer has its own, longer wait.
var DialWait = 4 * time.Second

// Connect reads the key (no session to open). After a dial that failed it dials her server once: until that goes
// through she is not connected, so her status keeps saying why (no internet) and whoever tries her again keeps trying.
func (m *TextMind) Connect(ctx context.Context) error {
	if m.net.err() != nil {
		if err := m.reach(ctx); err != nil {
			m.net.lost(err, m.try)
			return fmt.Errorf("text mind: %w", err)
		}
		m.net.found()
	}
	var b []byte
	if m.KeyFile != "" { // "" a server that asks for none (a local model, a test's fake: models.mind_url)
		var err error
		if b, err = os.ReadFile(m.KeyFile); err != nil {
			return fmt.Errorf("text mind: the key: %w", err)
		}
	}
	k := strings.TrimSpace(string(b))
	for _, l := range strings.Split(k, "\n") {
		if _, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.Contains(l, "KEY") {
			k = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	m.mu.Lock()
	m.key, m.connected = k, true
	if m.cancelled == nil {
		m.cancelled = map[int]bool{}
	}
	m.mu.Unlock()
	if m.Log != nil {
		m.Log("voice_connected", map[string]any{"model": m.Model, "text_mind": true})
		logSetup(m.Log, &m.setup, m.System, Offered(m.Tools, m.Offer))
	}
	return nil
}

func (m *TextMind) Connected() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.connected }

// client: her server's, with DialWait for its dial.
func (m *TextMind) client() *http.Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hc == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		wait := DialWait // as it is now: her tries go on after whoever set it
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			m.mu.Lock()
			dial := m.dial
			m.mu.Unlock()
			if dial == nil {
				dial = (&net.Dialer{}).DialContext
			}
			ctx, cancel := context.WithTimeout(ctx, wait)
			defer cancel()
			return dial(ctx, network, addr)
		}
		m.hc = &http.Client{Transport: tr}
	}
	return m.hc
}

// reach dials her server's address and closes it again: whether the network lets her through.
func (m *TextMind) reach(ctx context.Context) error {
	u, err := url.Parse(m.URL)
	if err != nil {
		return err
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443"}[u.Scheme]
		if port == "" {
			port = "80"
		}
	}
	m.client() // its dial
	m.mu.Lock()
	dial := m.hc.Transport.(*http.Transport).DialContext
	m.mu.Unlock()
	c, err := dial(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return err
	}
	return c.Close()
}

// try: one dial of her server while it is gone; reached, she is connected again.
func (m *TextMind) try(ctx context.Context) error {
	if err := m.reach(ctx); err != nil {
		return err
	}
	m.net.found()
	if err := m.Connect(context.WithoutCancel(ctx)); err != nil && m.Log != nil { // reached: what else is wrong is the turn's
		m.Log("mind_error", map[string]any{"err": err.Error(), "text_mind": true})
	}
	return nil
}

// dialFailed: the error is the network's before a connection stood (a name not found, an address not dialled).
func dialFailed(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	return errors.As(err, &dns) || errors.As(err, &op) && op.Op == "dial"
}
func (m *TextMind) Close() {
	m.mu.Lock()
	m.connected = false
	m.mu.Unlock()
	m.net.stop()
}
func (m *TextMind) SetVoiceName(string) {}
func (m *TextMind) Context(line string) { m.ContextKey("", line) }

// ContextKey queues a silent line for her next turn (one per key: the newest).
func (m *TextMind) ContextKey(key, line string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if key != "" {
		for i, c := range m.ctxq {
			if c.key == key {
				m.ctxq = append(m.ctxq[:i], m.ctxq[i+1:]...)
				break
			}
		}
	}
	if line != "" {
		m.ctxq = append(m.ctxq, ctxLine{key, line})
	}
}

// Forget starts a new conversation: the history is dropped, and a turn still open does not bring its own back.
func (m *TextMind) Forget() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.history = nil
	for _, a := range m.activity {
		if a != nil {
			a.history = nil
		}
	}
}

// Cancel stops delivering a turn's output.
func (m *TextMind) Cancel(id int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelLocked(id)
}

func (m *TextMind) cancelLocked(id int) {
	a := m.activity[id]
	if a == nil || m.cancelled[id] {
		return
	}
	m.cancelled[id] = true
	a.cancel()
	// A partial tool exchange cannot be used as the basis for the next turn.
	if m.nextID == id {
		m.history = a.history
	}
	a.history = nil
}

func (m *TextMind) Expire(id int, sent time.Time, budget time.Duration) (time.Duration, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := m.activity[id]
	if a == nil {
		return Now().Sub(sent), false
	}
	waited, expired := a.expiry(sent, budget)
	if expired {
		m.cancelLocked(id)
		if m.Log != nil {
			m.Log("text_mind_timeout_reset", map[string]any{"turn": id, "tool_timeout": a.running > 0})
		}
	}
	return waited, expired
}

// Turn sends a text turn; its events come on Out. While the last dial failed and none has gone through since, the turn
// of a person waits PersonWait for one try (WithByPerson) and any other fails at once; the tries go on by themselves.
func (m *TextMind) Turn(ctx context.Context, text string) (int, error) {
	if off := m.net.err(); off != nil {
		if byPerson(ctx) {
			off = m.net.await(ctx, m.try)
		} else {
			m.net.keep(m.try)
		}
		if off != nil {
			return 0, fmt.Errorf("text mind: %w", off)
		}
	}
	m.mu.Lock()
	if !m.connected {
		m.mu.Unlock()
		if err := m.Connect(ctx); err != nil {
			return 0, err
		}
		m.mu.Lock()
	}
	m.nextID++
	id := m.nextID
	if m.activity == nil {
		m.activity = make(map[int]*textTurn)
	}
	work, cancel := context.WithCancel(context.WithoutCancel(ctx))
	activity := &textTurn{cancel: cancel, history: m.history}
	m.activity[id] = activity
	user := nowLine()
	if len(m.ctxq) > 0 {
		var ls []string
		for _, c := range m.ctxq {
			ls = append(ls, c.text)
		}
		user += "\n" + reported(m.Reported) + "\n" + strings.Join(ls, "\n")
		m.ctxq = nil
	}
	m.history = append(m.history, map[string]any{"role": "user", "content": user + "\n\n" + text})
	m.mu.Unlock()
	go m.run(work, id, activity)
	return id, nil
}

func (m *TextMind) tools() []map[string]any {
	var out []map[string]any
	m.fmu.RLock()
	all := m.Tools
	m.fmu.RUnlock()
	for _, t := range Offered(all, m.Offer) {
		for _, f := range t.FunctionDeclarations {
			params := any(map[string]any{"type": "object", "properties": map[string]any{}})
			if f.ParametersJsonSchema != nil {
				params = f.ParametersJsonSchema
			}
			out = append(out, map[string]any{"type": "function", "function": map[string]any{
				"name": f.Name, "description": f.Description, "parameters": params}})
		}
	}
	return out
}

func (m *TextMind) deliver(e MindEvent) {
	m.mu.Lock()
	skip := m.cancelled[e.Turn]
	m.mu.Unlock()
	if !skip && m.Out != nil {
		m.Out <- e
	}
}

// run: the model, its tool calls answered, until it says something (six rounds at most).
func (m *TextMind) run(ctx context.Context, id int, activity *textTurn) {
	defer func() {
		activity.cancel()
		m.deliver(MindEvent{Turn: id, Kind: MindDone})
		m.mu.Lock()
		delete(m.activity, id)
		delete(m.cancelled, id)
		m.mu.Unlock()
	}()
	askedToCall := false // once in a turn (calledIn)
	for round := 0; round < 6; round++ {
		m.mu.Lock()
		if m.cancelled[id] {
			m.mu.Unlock()
			return
		}
		msgs := append([]map[string]any{{"role": "system", "content": m.System}}, m.history...)
		m.mu.Unlock()
		reply, err := m.chat(ctx, msgs)
		if err == nil {
			reply, err = m.calledIn(ctx, msgs, reply, &askedToCall)
			if err == nil && reply == nil { // a call as text again: the host's words, and nothing of it is kept
				m.deliver(MindEvent{Turn: id, Kind: MindWordless})
				return
			}
		}
		for asked := 1; err == nil && asked <= EnumAsks; asked++ {
			// a call with a value outside its declared enum goes neither to the tool nor into the history (the model
			// copies what it sees there): the same place is asked again with one line for this round only; still
			// wrong after EnumAsks, it goes on as before, and the tool's own rules judge it
			slips := m.enumSlips(reply)
			if len(slips) == 0 {
				break
			}
			var lines []string
			for _, sl := range slips {
				lines = append(lines, sl.line())
				if m.Log != nil {
					m.Log("mind_enum_slip", map[string]any{"tool": sl.tool, "field": sl.field, "asked_again": asked})
				}
			}
			again, aerr := m.chat(ctx, append(msgs[:len(msgs):len(msgs)], map[string]any{"role": "system", "content": strings.Join(lines, "\n")}))
			if aerr == nil {
				if w := m.written(again); w != nil && w.calls != nil { // put right, and written as text
					again, _ = m.calledIn(ctx, nil, again, &askedToCall)
				}
				if calls, _ := again["tool_calls"].([]any); len(calls) == 0 {
					// asked again, it dropped the call and only spoke ("I've set a reminder…" with nothing set, SITL
					// 2026-12-29): the call goes on as it was, and the tool's own rules judge it
					if m.Log != nil {
						m.Log("mind_enum_dropped", map[string]any{"asked_again": asked})
					}
					break
				}
			}
			reply, err = again, aerr
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if m.Log != nil {
				m.Log("mind_error", map[string]any{"err": err.Error(), "text_mind": true})
			}
			m.deliver(MindEvent{Turn: id, Kind: MindFailed, Err: err})
			return
		}
		m.mu.Lock()
		if m.cancelled[id] {
			m.mu.Unlock()
			return
		}
		m.history = append(m.history, reply)
		if len(m.history) > 40 {
			m.history = m.history[len(m.history)-40:]
		}
		m.mu.Unlock()
		calls, _ := reply["tool_calls"].([]any)
		if len(calls) == 0 {
			if s := strings.TrimSpace(fmt.Sprint(reply["content"])); s != "" && s != "<nil>" && !stageDirection(s) {
				m.deliver(MindEvent{Turn: id, Kind: MindSaid, Text: s})
			}
			return
		}
		for _, c := range calls {
			call, _ := c.(map[string]any)
			fn, _ := call["function"].(map[string]any)
			name, _ := fn["name"].(string)
			var args map[string]any
			if s, ok := fn["arguments"].(string); ok {
				_ = json.Unmarshal([]byte(s), &args)
			}
			m.mu.Lock()
			if m.cancelled[id] {
				m.mu.Unlock()
				return
			}
			activity.start(1)
			m.mu.Unlock()
			if m.fn(name) != nil { // a tool she was not given is no tool used (as the voice's)
				m.deliver(MindEvent{Turn: id, Kind: MindTool, Text: name})
			}
			result := map[string]any{"status": "error", "text": "no such tool here: " + name + ": nothing was done"}
			t0 := time.Now()
			toolCtx := ctx
			if f := m.fn(name); f != nil {
				m.mu.Lock()
				cancelled := m.cancelled[id]
				m.mu.Unlock()
				if cancelled {
					return
				}
				toolCtx = withToolTrace(ctx, id)
				result = f(toolCtx, args)
			}
			if m.Log != nil { // as the Live voice logs it: her screens and the SITL's monitors read it
				m.Log("tool", toolLogFields(toolCtx, map[string]any{"name": name, "args": args, "result": result, "ms": time.Since(t0).Milliseconds()}))
			}
			if Quiet(result) { // before the model reads it, as the voice's (MindToolQuiet)
				m.deliver(MindEvent{Turn: id, Kind: MindToolQuiet, Text: name})
			}
			b, _ := json.Marshal(result)
			m.mu.Lock()
			if m.cancelled[id] {
				m.mu.Unlock()
				return
			}
			m.history = append(m.history, map[string]any{"role": "tool", "tool_call_id": call["id"], "content": string(b)})
			activity.finish(Now())
			m.mu.Unlock()
		}
	}
}

// chat asks the model, then each fallback while the one before is busy (429, 5xx) or unreachable.
func (m *TextMind) chat(ctx context.Context, msgs []map[string]any) (map[string]any, error) {
	var err error
	for i, model := range append([]string{m.Model}, m.Fallbacks...) {
		var out map[string]any
		var busy bool
		wait := 90 * time.Second // the last model: as long as it takes
		if i < len(m.Fallbacks) {
			wait = TryWait // a next one is there: a model that hangs (Gemini at high demand) must not eat her turn
		}
		out, busy, err = m.chatWith(ctx, model, msgs, wait)
		if errors.Is(err, errBrokenCall) && ctx.Err() == nil { // once more: the model wrote a call its server could not read
			if m.Log != nil {
				m.Log("mind_retry", map[string]any{"model": model, "err": err.Error()})
			}
			out, busy, err = m.chatWith(ctx, model, msgs, wait)
		}
		if err == nil || !busy || ctx.Err() != nil {
			return out, err
		}
		if m.Log != nil && i < len(m.Fallbacks) {
			m.Log("mind_fallback", map[string]any{"model": model, "next": m.Fallbacks[i], "err": err.Error()})
		}
	}
	return nil, err
}

// EnumAsks: how often a round is asked again for a call whose value is outside its declared enum.
var EnumAsks = 2

// enumSlip: one argument of one call outside the values its declaration allows.
type enumSlip struct {
	tool, field string
	allowed     []string
}

func (sl enumSlip) line() string {
	return fmt.Sprintf("In your call of %s, %s must be exactly one of: %s.", sl.tool, sl.field, strings.Join(sl.allowed, ", "))
}

// enumSlips: the reply's calls checked against their tools' declared parameters: each top-level argument whose
// declaration has an enum and whose value is none of it. A tool not declared, or arguments that do not parse, are
// not judged here.
func (m *TextMind) enumSlips(reply map[string]any) []enumSlip {
	calls, _ := reply["tool_calls"].([]any)
	if len(calls) == 0 {
		return nil
	}
	params := map[string]any{}
	for _, t := range m.tools() {
		f, _ := t["function"].(map[string]any)
		if name, _ := f["name"].(string); name != "" {
			params[name] = f["parameters"]
		}
	}
	var out []enumSlip
	for _, c := range calls {
		call, _ := c.(map[string]any)
		fn, _ := call["function"].(map[string]any)
		name, _ := fn["name"].(string)
		var args map[string]any
		if s, ok := fn["arguments"].(string); !ok || json.Unmarshal([]byte(s), &args) != nil {
			continue
		}
		var decl struct {
			Properties map[string]struct {
				Enum []any `json:"enum"`
			} `json:"properties"`
		}
		b, _ := json.Marshal(params[name])
		if json.Unmarshal(b, &decl) != nil {
			continue
		}
		fields := make([]string, 0, len(decl.Properties))
		for field := range decl.Properties {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			enum := decl.Properties[field].Enum
			v, given := args[field]
			if len(enum) == 0 || !given {
				continue
			}
			allowed, ok := make([]string, len(enum)), false
			for i, e := range enum {
				allowed[i] = fmt.Sprint(e)
				ok = ok || fmt.Sprint(e) == fmt.Sprint(v)
			}
			if !ok {
				out = append(out, enumSlip{tool: name, field: field, allowed: allowed})
			}
		}
	}
	return out
}

// errBrokenCall: the server could not read the tool call its model wrote (ollama: 500 "error parsing tool call", a
// local gpt-oss writing `"also":[]"`). Not her fault and not the server's being busy: the same model is asked once
// more, and a second broken one ends the turn as before.
var errBrokenCall = errors.New("the model's tool call came broken")

// brokenCall: the answer says so.
func brokenCall(code int, msg string) bool {
	return code == http.StatusInternalServerError && strings.Contains(msg, "error parsing tool call")
}

// TryWait: how long a model is given while a fallback is behind it (her turn is ~10 s; Flash answers in 1-3).
var TryWait = 6 * time.Second

// busyStatus: the model is busy or out of its quota for now, not wrong: the next one may answer.
func busyStatus(code int) bool { return code == http.StatusTooManyRequests || code >= 500 }

func (m *TextMind) chatWith(ctx context.Context, model string, msgs []map[string]any, wait time.Duration) (map[string]any, bool, error) {
	body := map[string]any{"model": model, "messages": msgs}
	if m.Effort != "" {
		body["reasoning_effort"] = m.Effort
	}
	if ts := m.tools(); len(ts) > 0 {
		body["tools"] = ts
	}
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "POST", m.URL, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	m.mu.Lock()
	if m.key != "" {
		req.Header.Set("Authorization", "Bearer "+m.key)
	}
	m.mu.Unlock()
	resp, err := m.client().Do(req)
	if err != nil {
		if dialFailed(err) { // not connected now: her status says why, and she is tried again (Connect)
			m.mu.Lock()
			m.connected = false
			m.mu.Unlock()
			m.net.lost(err, m.try)
		}
		return nil, true, err // unreachable: the next model may be elsewhere
	}
	defer resp.Body.Close()
	m.net.found()
	var r struct {
		Choices []struct {
			Message map[string]any `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Usage *struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
		} `json:"usage"`
	}
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, &r); err != nil {
		var list []struct { // Gemini's errors come as a list: [{"error": {"message": …}}]
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &list) == nil && len(list) > 0 && list[0].Error.Message != "" {
			return nil, busyStatus(resp.StatusCode), fmt.Errorf("text mind: %s: %s: %s", model, resp.Status, list[0].Error.Message)
		}
		return nil, busyStatus(resp.StatusCode), fmt.Errorf("text mind: %s: %s: %w", model, resp.Status, err)
	}
	if r.Error != nil {
		if brokenCall(resp.StatusCode, r.Error.Message) {
			return nil, busyStatus(resp.StatusCode), fmt.Errorf("%w: text mind: %s: %s", errBrokenCall, model, r.Error.Message)
		}
		return nil, busyStatus(resp.StatusCode), fmt.Errorf("text mind: %s: %s", model, r.Error.Message)
	}
	if len(r.Choices) == 0 {
		return nil, busyStatus(resp.StatusCode), fmt.Errorf("text mind: %s: %s: no choice", model, resp.Status)
	}
	if r.Usage != nil && m.Log != nil { // the cost of a round (the SITL's metrics: tokens per turn)
		ts, _ := body["tools"].([]map[string]any)
		m.Log("mind_usage", map[string]any{"prompt_tokens": r.Usage.Prompt, "completion_tokens": r.Usage.Completion, "tools": len(ts), "model": model})
	}
	msg := r.Choices[0].Message
	out := map[string]any{"role": "assistant", "content": msg["content"]}
	if tc, ok := msg["tool_calls"]; ok && tc != nil {
		out["tool_calls"] = tc
	}
	return out, false, nil
}

// stageDirection: a reply that is only a parenthesised aside ("(The narration speaks for itself.)", "(quiet)"): a
// text model's way of saying nothing, which Gemini Live does not voice; said, it would be read out (2026-11-28)
func stageDirection(s string) bool {
	return strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && !strings.Contains(s[1:len(s)-1], "(")
}
