//go:build !grpc

package web

import "testing"

// A build without the tag grpc serves HTTP alone: a config that asks for gRPC is told so in her log, and her panel
// still answers (nina-live docs/design/qt-view.md: the HTTP panel is in every build).
func TestABuildWithoutGrpcSaysSoAndServesHTTP(t *testing.T) {
	h := newFakeHost()
	runWeb(t, &Web{Addr: "127.0.0.1:0", Grpc: "127.0.0.1:0"}, h)
	if e := h.logged(t, "web", "addr"); e["addr"] == "" {
		t.Fatal("her panel did not start")
	}
	if e := h.logged(t, "web", "error"); e["grpc"] != "127.0.0.1:0" {
		t.Fatalf("the missing gRPC is not said: %v", e)
	}
}
