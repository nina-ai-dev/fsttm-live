//go:build grpc

package web

import (
	"context"
	"strings"
	"testing"
	"time"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

// Her panel on gRPC alone (addr ""): a car's core, gRPC its only transport. Its calls are answered (the same handler,
// in process), her facts' panel names the gRPC address and no web one, and nothing listens on HTTP.
func TestHerPanelOnGRPCAlone(t *testing.T) {
	h := newFakeHost()
	runWeb(t, &Web{Addr: "", Grpc: "127.0.0.1:0"}, h)
	if a := h.logged(t, "web", "token")["addr"]; a != "" {
		t.Fatalf("her panel's HTTP listens at %v: gRPC alone asked", a)
	}
	addr := h.logged(t, "web", "grpc")["grpc"].(string)
	cc, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	c := panelv1.NewPanelClient(cc)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var st *panelv1.State
	for st == nil || st.GetFacts().GetPanel().GetGrpc() == "" { // her facts are told once the panel is up
		if st, err = c.GetState(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if p := st.GetFacts().GetPanel(); p.GetWeb() != "" || !strings.HasSuffix(p.GetGrpc(), addr[strings.LastIndex(addr, ":"):]) {
		t.Fatalf("her facts' panel %v: want gRPC %s alone", p, addr)
	}
	if _, err := c.Do(ctx, &panelv1.Action{Action: "sleep", Arg: "x"}); err != nil { // an act, through the handler to her
		t.Fatal(err)
	}
	h.mu.Lock()
	done := append([][2]string(nil), h.done...)
	h.mu.Unlock()
	if len(done) != 1 || done[0] != [2]string{"sleep", "x"} {
		t.Fatalf("her acts %v: want sleep x", done)
	}
}

// What gRPC alone cannot be is refused at its start, said: nowhere to serve, or guests (a QR code to her HTTP).
func TestGRPCAloneRefusesWhatItCannotBe(t *testing.T) {
	for name, w := range map[string]*Web{
		"nowhere": {Addr: "", Grpc: ""},
		"guests":  {Addr: "", Grpc: "127.0.0.1:0", Guests: &Guests{}},
	} {
		err := w.Run(context.Background(), newFakeHost())
		if err == nil {
			t.Fatalf("%s: started", name)
		}
	}
}
