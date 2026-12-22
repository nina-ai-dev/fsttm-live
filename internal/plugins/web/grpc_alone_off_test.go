//go:build !grpc

package web

import (
	"context"
	"strings"
	"testing"
)

// A build without gRPC asked for her panel on gRPC alone: refused at the start, said (else she would be reached nowhere).
func TestGRPCAloneWithoutGRPCInTheBuildIsRefused(t *testing.T) {
	err := (&Web{Addr: "", Grpc: "127.0.0.1:0"}).Run(context.Background(), newFakeHost())
	if err == nil || !strings.Contains(err.Error(), "-tags grpc") {
		t.Fatalf("got %v", err)
	}
}
