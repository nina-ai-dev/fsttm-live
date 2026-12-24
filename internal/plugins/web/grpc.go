//go:build grpc

// grpc.go: her panel over gRPC (api/panel/v1/panel.proto; the qt-view design, step 3), in a build with the tag grpc
// only. Each call is answered by her panel's own HTTP handler, in this process: the same routes, the same JSON, the same
// checks (her token: the call's "authorization" metadata, as the HTTP header; her writers and guests: the caller's
// address). Its JSON is read into panel.proto's typed messages (typed.go); a typed request goes to it as the JSON her
// panel takes. So what a browser sees on her panel is what a gRPC client (a car's Qt/QML head unit) gets.
//
// A refusal is the call's error: 401 Unauthenticated, 403 PermissionDenied, 404 NotFound, 400 InvalidArgument (with
// her panel's {"error"} words), any other an Unavailable with its text. A stale screen write is an answer (ScreenAnswer).
package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func init() { serveGRPC = serveGRPCPanel }

// ServeGRPC: panel.v1 on addr, each call answered by panel (an http.Handler: her panel's own, or a proxy to one: the
// tests' bridge to a fake panel, cmd/panel-bridge), until ctx ends.
// addr as Listen reads it (host:port, port 0 random; unix:/path).
func ServeGRPC(ctx context.Context, addr string, panel http.Handler, log func(string, map[string]any)) error {
	ln, err := Listen(addr)
	if err != nil {
		return err
	}
	return serveGRPCPanel(ctx, ln, panel, log)
}

func serveGRPCPanel(ctx context.Context, ln net.Listener, panel http.Handler, log func(string, map[string]any)) error {
	s := grpc.NewServer()
	panelv1.RegisterPanelServer(s, &grpcPanel{panel: panel})
	log("web", map[string]any{"grpc": Bound(ln)})
	go func() { <-ctx.Done(); s.Stop() }()
	return s.Serve(ln)
}

type grpcPanel struct{ panel http.Handler }

// request: the HTTP request her panel would have had from this call's caller: its address, its token, its body.
func (g *grpcPanel) request(ctx context.Context, method, path string, body any) (*http.Request, error) {
	rd := io.Reader(http.NoBody)
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		rd = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, "http://grpc"+path, rd)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if p, ok := peer.FromContext(ctx); ok && p.Addr != nil {
		r.RemoteAddr = p.Addr.String()
	}
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if a := md.Get("authorization"); len(a) > 0 {
			r.Header.Set("Authorization", a[0])
		}
	}
	return r, nil
}

// call: her panel's answer to the call, as JSON (a refusal: the call's error).
func (g *grpcPanel) call(ctx context.Context, method, path string, body any) (map[string]any, any, error) {
	m, v, _, err := g.callWith(ctx, method, path, body)
	return m, v, err
}

// callWith: call, and the answer's headers.
func (g *grpcPanel) callWith(ctx context.Context, method, path string, body any) (map[string]any, any, http.Header, error) {
	r, err := g.request(ctx, method, path, body)
	if err != nil {
		return nil, nil, nil, err
	}
	rec := &recorder{header: http.Header{}}
	g.panel.ServeHTTP(rec, r)
	v, err := answer(rec.status(), rec.buf.Bytes())
	m, _ := v.(map[string]any)
	return m, v, rec.header, err
}

// answer: her panel's answer as JSON, or the refusal as an error.
func answer(code int, b []byte) (any, error) {
	text := strings.TrimSpace(string(b))
	var v any
	jsonErr := json.Unmarshal(b, &v)
	switch {
	case code == http.StatusUnauthorized:
		return nil, status.Error(codes.Unauthenticated, text)
	case code == http.StatusForbidden:
		return nil, status.Error(codes.PermissionDenied, text)
	case code == http.StatusNotFound:
		return nil, status.Error(codes.NotFound, text)
	case code == http.StatusBadRequest:
		if m, ok := v.(map[string]any); ok && m["error"] != nil {
			text, _ = m["error"].(string)
		}
		return nil, status.Error(codes.InvalidArgument, text)
	case jsonErr != nil || code >= 500:
		return nil, status.Errorf(codes.Unavailable, "her panel answered %d: %.200s", code, text)
	}
	return v, nil
}

func (g *grpcPanel) GetState(ctx context.Context, _ *emptypb.Empty) (*panelv1.State, error) {
	m, _, err := g.call(ctx, http.MethodGet, "/api/state", nil)
	if err != nil {
		return nil, err
	}
	out := &panelv1.State{}
	return out, read(projState(m), out)
}

func (g *grpcPanel) events(ctx context.Context, path string) (*panelv1.Events, error) {
	_, v, h, err := g.callWith(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	// the list's last number and its run, from the answer's headers (order.go); a panel from before them says none: 0
	out := &panelv1.Events{Run: h.Get(HeaderRun)}
	out.Through, _ = strconv.ParseUint(h.Get(HeaderThrough), 10, 64)
	list, _ := v.([]any)
	for _, x := range list {
		if e, ok := x.(map[string]any); ok {
			if ev := typedEvent(e); ev != nil {
				out.Events = append(out.Events, ev)
			}
		}
	}
	return out, nil
}

func (g *grpcPanel) GetConversation(ctx context.Context, _ *emptypb.Empty) (*panelv1.Events, error) {
	return g.events(ctx, "/api/conversation")
}
func (g *grpcPanel) GetRecent(ctx context.Context, _ *emptypb.Empty) (*panelv1.Events, error) {
	return g.events(ctx, "/api/recent")
}

func (g *grpcPanel) Do(ctx context.Context, a *panelv1.Action) (*panelv1.Status, error) {
	m, _, err := g.call(ctx, http.MethodPost, "/api/do", map[string]string{"action": a.GetAction(), "arg": a.GetArg()})
	if err != nil {
		return nil, err
	}
	out := &panelv1.Status{}
	return out, read(m, out)
}

func (g *grpcPanel) SetPrefs(ctx context.Context, p *panelv1.Prefs) (*panelv1.Prefs, error) {
	m, _, err := g.call(ctx, http.MethodPost, "/api/prefs", toJSON(p.ProtoReflect()))
	if err != nil {
		return nil, err
	}
	out := &panelv1.Prefs{}
	return out, read(projPrefs(m), out)
}

func (g *grpcPanel) SetScreen(ctx context.Context, w *panelv1.ScreenWrite) (*panelv1.ScreenAnswer, error) {
	m, _, err := g.call(ctx, http.MethodPost, "/api/screen", screenBody(w))
	if err != nil {
		return nil, err
	}
	if sc, ok := m["screen"].(map[string]any); ok {
		m["screen"] = projScreen(sc)
	}
	out := &panelv1.ScreenAnswer{}
	return out, read(m, out)
}

// Stream: her panel's event stream (/api/events, its SSE), each event of a typed kind as it comes: her status, then
// each event her pages are shown (the same filter: it is the same handler).
func (g *grpcPanel) Stream(_ *emptypb.Empty, st grpc.ServerStreamingServer[panelv1.Event]) error {
	ctx, cancel := context.WithCancel(st.Context())
	defer cancel()
	r, err := g.request(ctx, http.MethodGet, "/api/events", nil)
	if err != nil {
		return err
	}
	pr, pw := io.Pipe()
	sw := &streamWriter{header: http.Header{}, pipe: pw}
	done := make(chan struct{})
	go func() {
		defer close(done)
		g.panel.ServeHTTP(sw, r)
		pw.Close()
	}()
	defer func() { cancel(); pr.Close(); <-done }() // a write held by a gone reader returns, and the handler ends
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64<<10), 8<<20) // an event may be large (her conversation's lines, a card's options)
	kind, id := "", ""
	for sc.Scan() {
		line := sc.Text()
		if line == "" { // an event ends: the next names its own kind and its own number
			kind, id = "", ""
			continue
		}
		if k, ok := strings.CutPrefix(line, "event: "); ok {
			kind = k
			continue
		}
		if i, ok := strings.CutPrefix(line, "id: "); ok {
			id = i
			continue
		}
		d, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var e map[string]any
		if json.Unmarshal([]byte(d), &e) != nil {
			continue
		}
		var ev *panelv1.Event
		switch kind {
		case "status":
			s := &panelv1.Status{}
			if read(e, s) == nil {
				ev = &panelv1.Event{Kind: &panelv1.Event_Status{Status: s}}
			}
		case "ev":
			ev = typedEvent(e)
		}
		if ev == nil {
			continue // a kind not typed yet: HTTP only
		}
		ev.Run, ev.Seq = numberOf(id)
		if err := st.Send(ev); err != nil {
			return err
		}
	}
	<-done
	if c := sw.status(); c >= 300 { // refused before any event: the refusal's words were kept, not streamed
		_, err := answer(c, sw.refused.Bytes())
		if err == nil {
			err = status.Errorf(codes.Unavailable, "her panel answered %d", c)
		}
		return err
	}
	return ctx.Err()
}

// numberOf: an event's run and number from its id line, "<run>.<seq>" (order.go); none, or not one: "" and 0.
func numberOf(id string) (run string, seq uint64) {
	i := strings.LastIndexByte(id, '.')
	if i <= 0 {
		return "", 0
	}
	n, err := strconv.ParseUint(id[i+1:], 10, 64)
	if err != nil {
		return "", 0
	}
	return id[:i], n
}

// recorder: one answer of her panel's, kept.
type recorder struct {
	header http.Header
	code   int
	buf    bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(c int) {
	if r.code == 0 {
		r.code = c
	}
}
func (r *recorder) Write(b []byte) (int, error) { r.WriteHeader(http.StatusOK); return r.buf.Write(b) }
func (r *recorder) status() int {
	if r.code == 0 {
		return http.StatusOK
	}
	return r.code
}

// streamWriter: her event stream's answer, its lines into a pipe as they are written (Flush: nothing to do, a pipe
// holds nothing); a refusal's words kept apart instead.
type streamWriter struct {
	header  http.Header
	pipe    *io.PipeWriter
	mu      sync.Mutex
	code    int
	refused bytes.Buffer
}

func (s *streamWriter) Header() http.Header { return s.header }
func (s *streamWriter) WriteHeader(c int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == 0 {
		s.code = c
	}
}
func (s *streamWriter) Write(b []byte) (int, error) {
	s.WriteHeader(http.StatusOK)
	if s.status() >= 300 {
		return s.refused.Write(b)
	}
	return s.pipe.Write(b)
}
func (s *streamWriter) Flush() {}
func (s *streamWriter) status() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == 0 {
		return http.StatusOK
	}
	return s.code
}
