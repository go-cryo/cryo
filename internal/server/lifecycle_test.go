package server

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestRunShutsDownWhenTheContextEnds(t *testing.T) {
	srv := newTestServer(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the context ended")
	}
}

func TestRunReturnsTheListenError(t *testing.T) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	srv := newTestServer(t, false)
	srv.HTTPServer.Addr = listener.Addr().String()

	if err := srv.Run(context.Background()); err == nil {
		t.Fatal("Run on a busy port returned no error")
	}
}
