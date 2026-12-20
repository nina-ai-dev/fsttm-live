//go:build grpc

package web

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	panelv1 "github.com/nina-ai-dev/fsttm-live/api/panel/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

// both: her panel served over HTTP and gRPC at once, from one core.
func both(t *testing.T, w *Web) (h *fakeHost, base string, c *panelv1.PanelClient) {
	t.Helper()
	h = newFakeHost()
	w.Addr, w.Grpc = "127.0.0.1:0", "127.0.0.1:0"
	runWeb(t, w, h)
	base = "http://" + h.logged(t, "web", "addr")["addr"].(string)
	cc, err := grpc.NewClient(h.logged(t, "web", "grpc")["grpc"].(string), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cc.Close() })
	return h, base, panelv1.NewPanelClient(cc)
}

// overHTTP: her panel's HTTP answer, as JSON.
func overHTTP(t *testing.T, method, url string, body any) any {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	r, _ := http.NewRequest(method, url, rd)
	r.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var v any
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return v
}

func asJSON(v *structpb.Value) any {
	b, _ := json.Marshal(v.AsInterface())
	var x any
	json.Unmarshal(b, &x)
	return x
}

func TestEachCallAnswersTheSameOverHTTPAndGRPC(t *testing.T) {
	h, base, c := both(t, &Web{})
	ctx := context.Background()
	h.emit(map[string]any{"ev": "settings", "plugins": []any{"tuya"}}) // a sticky fact, in /api/state's facts
	time.Sleep(100 * time.Millisecond)

	g, err := c.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := overHTTP(t, "GET", base+"/api/state", nil); !reflect.DeepEqual(asJSON(g), want) {
		t.Errorf("State:\n grpc %v\n http %v", asJSON(g), want)
	}
	for name, call := range map[string]func(context.Context, ...grpc.CallOption) (*structpb.Value, error){
		"/api/conversation": c.Conversation, "/api/recent": c.Recent,
	} {
		g, err := call(ctx)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if want := overHTTP(t, "GET", base+name, nil); !reflect.DeepEqual(asJSON(g), want) {
			t.Errorf("%s:\n grpc %v\n http %v", name, asJSON(g), want)
		}
	}

	// an action: done once by each transport, alike, and the same answer (her status)
	g, err = c.Do(ctx, &panelv1.Action{Action: "type", Arg: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	want := overHTTP(t, "POST", base+"/api/do", map[string]string{"action": "type", "arg": "hello"})
	if !reflect.DeepEqual(asJSON(g), want) {
		t.Errorf("Do:\n grpc %v\n http %v", asJSON(g), want)
	}
	if h.done[0] != h.done[1] || h.done[0] != [2]string{"type", "hello"} {
		t.Errorf("the actions done: %v", h.done)
	}

	// her prefs: the same patch, the same answer; a bad one refused alike, as JSON ({error}, her screens read it)
	v, _ := structpb.NewValue(map[string]any{"voice": false})
	g, err = c.Prefs(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	if want := overHTTP(t, "POST", base+"/api/prefs", map[string]any{"voice": false}); !reflect.DeepEqual(asJSON(g), want) {
		t.Errorf("Prefs:\n grpc %v\n http %v", asJSON(g), want)
	}
	bad, _ := structpb.NewValue(map[string]any{"no_such": 1})
	g, err = c.Prefs(ctx, bad)
	if err != nil {
		t.Fatalf("a refused patch is her panel's {error}, not the call's: %v", err)
	}
	if e, _ := g.AsInterface().(map[string]any)["error"].(string); !strings.Contains(e, "no_such") {
		t.Errorf("CONTROL: the bad patch's error: %v", g.AsInterface())
	}

	// what a screen shows, kept by her panel: told over gRPC, read over HTTP
	sc, _ := structpb.NewValue(map[string]any{"guests": map[string]any{}, "openGuest": "weather", "stg": nil})
	if _, err := c.Screen(ctx, sc); err != nil {
		t.Fatal(err)
	}
	st := overHTTP(t, "GET", base+"/api/state", nil).(map[string]any)
	if open := st["facts"].(map[string]any)["screen"].(map[string]any)["openGuest"]; open != "weather" {
		t.Errorf("the screen told over gRPC, read over HTTP: %v", open)
	}
}

func TestHerEventsComeOverGRPCAsOverHTTP(t *testing.T) {
	h, base, c := both(t, &Web{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	evs, err := c.Events(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/events", nil)
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	first, err := evs.Recv()
	if err != nil || first.Kind != "status" {
		t.Fatalf("first: %v %v", first, err)
	}
	for h.subscribers() < 3 { // her facts', the HTTP stream's, the gRPC stream's
		time.Sleep(10 * time.Millisecond)
	}
	h.emit(map[string]any{"ev": "kept_back", "x": 1}) // not shown to her pages: neither stream has it
	h.emit(map[string]any{"ev": "turn", "text": "hi", "n": 2})

	got, err := evs.Recv()
	if err != nil {
		t.Fatal(err)
	}
	sse := bufio.NewScanner(res.Body)
	var httpEv any
	for sse.Scan() {
		if d, ok := strings.CutPrefix(sse.Text(), "data: "); ok && strings.Contains(d, `"ev"`) {
			json.Unmarshal([]byte(d), &httpEv)
			break
		}
	}
	if got.Kind != "ev" || !reflect.DeepEqual(asJSON(got.Data), httpEv) {
		t.Errorf("the event:\n grpc %s %v\n http %v", got.Kind, asJSON(got.Data), httpEv)
	}
	if m, _ := httpEv.(map[string]any); m["ev"] != "turn" {
		t.Errorf("CONTROL: the HTTP stream's first event: %v", httpEv)
	}
}

func TestGRPCAsksForHerPanelsTokenAsHTTPDoes(t *testing.T) {
	dir := t.TempDir()
	tok := filepath.Join(dir, "token")
	os.WriteFile(tok, []byte("invented-token-0123456789abcdef\n"), 0o600)
	_, _, c := both(t, &Web{TokenFile: tok})
	_, err := c.State(context.Background())
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("without her token: %v", err)
	}
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer invented-token-0123456789abcdef")
	if _, err := c.State(ctx); err != nil {
		t.Fatalf("CONTROL: with her token: %v", err)
	}
	evs, err := c.Events(context.Background())
	if err == nil {
		_, err = evs.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("her events without her token: %v", err)
	}
}
