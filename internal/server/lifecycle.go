package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/gin-gonic/gin"
	wideevent "github.com/govengers/wide-event-logger"
)

// shutdownTimeout bounds the drain of in-flight requests; with the drain delay and the metrics server it
// stays below the 30 s default termination grace period.
const shutdownTimeout = 15 * time.Second

// newHTTPServer serves handler with every timeout set, so slow or idle clients cannot hold connections
// (LAY-006). Routes that run restic lift the write timeout with withoutWriteDeadline.
func newHTTPServer(port int, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              fmt.Sprintf(":%d", port),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}

// Run serves until ctx ends, then fails readiness and waits DrainDelay so load balancers stop routing to
// the process, and shuts down: in-flight requests finish within shutdownTimeout (LAY-003). It returns
// early when the listener fails.
func (s *Server) Run(ctx context.Context) error {
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- Recovering(s.httpServer.ListenAndServe)() }()

	select {
	case err := <-serveErrors:
		return fmt.Errorf("serve http: %w", err)
	case <-ctx.Done():
	}

	s.health.SetDraining()
	time.Sleep(s.drainDelay)
	shutdownContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := s.httpServer.Shutdown(shutdownContext); err != nil {
		return errors.Join(fmt.Errorf("shut down http server: %w", err), s.httpServer.Close())
	}
	return nil
}

// withoutWriteDeadline lifts the server's WriteTimeout for a route that runs restic: check and ls on a
// large repository take minutes. Without support for deadlines the timeout stays.
func withoutWriteDeadline(ginContext *gin.Context) {
	if err := http.NewResponseController(ginContext.Writer).SetWriteDeadline(time.Time{}); err != nil { // unsupported: the timeout stays, as documented
		wideevent.FromContext(ginContext.Request.Context()).Err("server.write_deadline_error", err)
	}
	ginContext.Next()
}

// Recovering turns a panic in work into its error (CON-001), for every goroutine the controller starts.
func Recovering(work func() error) func() error {
	return func() (err error) {
		defer func() {
			if recovered := recover(); recovered != nil {
				err = fmt.Errorf("panic: %v\n%s", recovered, debug.Stack())
			}
		}()
		return work()
	}
}
