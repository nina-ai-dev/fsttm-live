//go:build grpc

// grpc.go: her panel over gRPC (api/panel/v1/panel.proto; nina-live docs/design/qt-view.md, step 3), in a build with
// the tag grpc only. Each call is answered by her panel's own HTTP handler, in this process: the same routes, the same
// JSON, the same checks (her token: the call's "authorization" metadata, as the HTTP header; her writers and guests:
// the caller's address). So what a browser sees on her panel is what a gRPC client (a car's Qt/QML head unit) gets,
// and nothing here can drift from it.
//
// An answer her panel gives as JSON is the call's answer, an {"error": …} included (her screens read it so); a refusal
// is the call's error: 401 Unauthenticated, 403 PermissionDenied, 404 NotFound, any other an Unavailable with its text.
package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
)

func init() { serveGRPC = serveGRPCPanel }

func serveGRPCPanel(ctx context.Context, addr string, panel http.Handler, log func(string, map[string]any)) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s := grpc.NewServer()
	panelv1.RegisterPanelServer(s, &grpcPanel{panel: panel})
	log("web", map[string]any{"grpc": ln.Addr().String()})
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

func (g *grpcPanel) call(ctx context.Context, method, path string, body any) (*structpb.Value, error) {
	r, err := g.request(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	rec := &recorder{header: http.Header{}}
	g.panel.ServeHTTP(rec, r)
	return answer(rec.status(), rec.buf.Bytes())
}

// answer: her panel's answer as the call's: its JSON, or the refusal as an error.
func answer(code int, b []byte) (*structpb.Value, error) {
	text := strings.TrimSpace(string(b))
	switch {
	case code == http.StatusUnauthorized:
		return nil, status.Error(codes.Unauthenticated, text)
	case code == http.StatusForbidden:
		return nil, status.Error(codes.PermissionDenied, text)
	case code == http.StatusNotFound:
		return nil, status.Error(codes.NotFound, text)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, status.Errorf(codes.Unavailable, "her panel answered %d: %.200s", code, text)
	}
	out, err := structpb.NewValue(v)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	return out, nil
}

func (g *grpcPanel) State(ctx context.Context, _ *emptypb.Empty) (*structpb.Value, error) {
	return g.call(ctx, http.MethodGet, "/api/state", nil)
}
func (g *grpcPanel) Conversation(ctx context.Context, _ *emptypb.Empty) (*structpb.Value, error) {
	return g.call(ctx, http.MethodGet, "/api/conversation", nil)
}
func (g *grpcPanel) Recent(ctx context.Context, _ *emptypb.Empty) (*structpb.Value, error) {
	return g.call(ctx, http.MethodGet, "/api/recent", nil)
}
func (g *grpcPanel) Do(ctx context.Context, a *panelv1.Action) (*structpb.Value, error) {
	return g.call(ctx, http.MethodPost, "/api/do", map[string]string{"action": a.GetAction(), "arg": a.GetArg()})
}
func (g *grpcPanel) Prefs(ctx context.Context, v *structpb.Value) (*structpb.Value, error) {
	return g.call(ctx, http.MethodPost, "/api/prefs", v.AsInterface())
}
func (g *grpcPanel) Screen(ctx context.Context, v *structpb.Value) (*structpb.Value, error) {
	return g.call(ctx, http.MethodPost, "/api/screen", v.AsInterface())
}
func (g *grpcPanel) Guest(ctx context.Context, v *structpb.Value) (*structpb.Value, error) {
	return g.call(ctx, http.MethodPost, "/api/guest", v.AsInterface())
}

// Events: her panel's event stream (/api/events, its SSE), each event as it comes: "status", then "ev" for each
// event her pages are shown (the same filter: it is the same handler).
func (g *grpcPanel) Events(_ *emptypb.Empty, st grpc.ServerStreamingServer[panelv1.Event]) error {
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
	kind := ""
	for sc.Scan() {
		line := sc.Text()
		if k, ok := strings.CutPrefix(line, "event: "); ok {
			kind = k
			continue
		}
		d, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var v any
		if err := json.Unmarshal([]byte(d), &v); err != nil {
			continue
		}
		data, err := structpb.NewValue(v)
		if err != nil {
			continue
		}
		if err := st.Send(&panelv1.Event{Kind: kind, Data: data}); err != nil {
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
