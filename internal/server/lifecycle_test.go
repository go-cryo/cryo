package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRunShutsDownWhenTheContextEnds(t *testing.T) {
	srv, _ := newObservedServer(t, false)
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
	srv, _ := newObservedServer(t, false)
	srv.HttpServer.Addr = listener.Addr().String()

	if err := srv.Run(context.Background()); err == nil {
		t.Fatal("Run on a busy port returned no error")
	}
}

func TestWithoutWriteDeadlineOutlivesTheWriteTimeout(t *testing.T) {
	engine := gin.New()
	engine.GET("/slow", withoutWriteDeadline, func(ginContext *gin.Context) {
		time.Sleep(200 * time.Millisecond)
		ginContext.String(http.StatusOK, "done")
	})
	testServer := httptest.NewUnstartedServer(engine)
	testServer.Config.WriteTimeout = 50 * time.Millisecond
	testServer.Start()
	defer testServer.Close()

	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, testServer.URL+"/slow", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	response, err := testServer.Client().Do(request)
	if err != nil {
		t.Fatalf("GET /slow: %v", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || string(body) != "done" {
		t.Fatalf("body = %q, err = %v", body, err)
	}
}
