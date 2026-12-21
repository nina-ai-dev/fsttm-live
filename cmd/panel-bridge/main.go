//go:build grpc

// panel-bridge: her panel's gRPC (api/panel/v1) in front of a panel's HTTP at another address, for tests: a view that
// speaks gRPC (a Qt/QML client) and a browser on the same panel, a fake one included (her screens' test suite). Each
// call goes through the same typed adapter as her panel's own gRPC (internal/plugins/web), its HTTP to -panel. Not for
// a deployment: her panel serves gRPC itself (web.grpc), with its writers' rules by the caller's address, which a
// bridge would hide behind its own.
//
//	go run -tags grpc ./cmd/panel-bridge -panel http://127.0.0.1:8770 -grpc 127.0.0.1:8771
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"syscall"

	"github.com/nina-ai-dev/fsttm-live/internal/plugins/web"
)

func main() {
	panel := flag.String("panel", "http://127.0.0.1:8770", "her panel's HTTP")
	addr := flag.String("grpc", "127.0.0.1:8771", "where to serve panel.v1: host:port (port 0: a random one) or unix:/path")
	flag.Parse()
	u, err := url.Parse(*panel)
	if err != nil || u.Host == "" {
		fmt.Fprintln(os.Stderr, "panel-bridge: -panel is not a URL:", *panel)
		os.Exit(2)
	}
	px := httputil.NewSingleHostReverseProxy(u)
	px.FlushInterval = -1 // her events as they come
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := func(kind string, f map[string]any) { // one JSON line each: the address served, for a test to wait on
		f["kind"] = kind
		b, _ := json.Marshal(f)
		fmt.Println(string(b))
	}
	if err := web.ServeGRPC(ctx, *addr, px, log); err != nil && ctx.Err() == nil {
		fmt.Fprintln(os.Stderr, "panel-bridge:", err)
		os.Exit(1)
	}
}
