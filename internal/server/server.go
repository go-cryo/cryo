// Package server builds cryo's HTTP side: the gin router with its recovery, the request's wide event
// and metrics, the probes, the version, the login routes, the livewire API behind the authentication,
// the socket and the embedded UI last; and Run, which serves it until shutdown.
package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/govengers/auth"
	authginadapter "github.com/govengers/auth/ginadapter"
	"github.com/govengers/livewire"
	"github.com/govengers/livewire/ginadapter"
	telemetrygin "github.com/govengers/telemetry/ginadapter"
	"github.com/govengers/telemetry/health"
	wideevent "github.com/govengers/wide-event-logger"
	wideeventgin "github.com/govengers/wide-event-logger/ginadapter"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/go-cryo/cryo/internal/web"
)

// socketRoute is the live socket below the API's base path.
const socketRoute = "/socket"

// longReads are the API routes that run restic, which takes minutes on a large repository: they lift
// the server's WriteTimeout.
var longReads = []string{
	"/repositories/:namespace/:name/check",
	"/repositories/:namespace/:name/snapshots",
	"/repositories/:namespace/:name/snapshots/:snapshotId/browse",
}

// Authentication serves the login routes and guards the API.
type Authentication interface {
	// Routes are the plain HTTP routes of the logins, mounted on the root.
	Routes() []auth.Route
	// Middleware puts the request's identity into its context or answers 401.
	Middleware(next http.Handler) http.Handler
}

// Options configures New.
type Options struct {
	ServiceVersion    string
	DevMode           bool
	Port              int
	HealthEndpoint    string                // the legacy liveness alias below the API's base path, e.g. /health
	Emitter           wideevent.Emitter     // receives the wide event of every request; required
	LogUIRequests     bool                  // keeps the events of UI asset requests (ACCESS_LOGS=ui)
	DrainDelay        time.Duration         // between the end of Run's context and the shutdown
	Health            *health.Health        // liveness and readiness probes; required
	MetricsRegisterer prometheus.Registerer // receives the request metrics; required
	Engine            *livewire.Engine      // the API; required
	Authentication    Authentication        // required
}

// Server is the router and the HTTP server that serves it.
type Server struct {
	Engine     *gin.Engine
	httpServer *http.Server
	health     *health.Health // set draining when Run's context ends
	drainDelay time.Duration
}

// New builds the router with every route, in this order: the probes (no authentication, no
// events), the version, the login routes, the API behind the authentication, the socket outside it
// (its identity comes from the engine, a gone one closes 4401) and the UI for every other path.
func New(options *Options) (*Server, error) {
	if options == nil || options.Emitter == nil || options.Health == nil || options.MetricsRegisterer == nil || options.Engine == nil || options.Authentication == nil {
		return nil, errors.New("server: options with Emitter, Health, MetricsRegisterer, Engine and Authentication are required")
	}
	if !options.DevMode {
		gin.SetMode(gin.ReleaseMode)
	}
	basePath := options.Engine.Registry().BasePath()
	wideEvents, err := wideeventgin.NewMiddleware(wideEventOptions(options))
	if err != nil {
		return nil, fmt.Errorf("create wide event middleware: %w", err)
	}
	requestMetrics, err := telemetrygin.NewMetricsMiddleware(metricsOptions(options))
	if err != nil {
		return nil, fmt.Errorf("create request metrics middleware: %w", err)
	}

	router := gin.New()
	router.Use(recovery(), securityHeaders, wideEvents, requestMetrics)
	telemetrygin.RegisterHealthRoutes(router, options.Health)
	router.GET(legacyHealthRoute(options), func(ginContext *gin.Context) {
		ginContext.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	router.GET(basePath+"/version", func(ginContext *gin.Context) {
		ginContext.JSON(http.StatusOK, gin.H{"version": options.ServiceVersion})
	})
	authginadapter.RegisterRoutes(router, options.Authentication.Routes())

	api := router.Group("", refuseCrossSite, authginadapter.Middleware(options.Authentication.Middleware), liftWriteDeadline(basePath))
	if err := ginadapter.RegisterRoutes(api, &ginadapter.Options{Engine: options.Engine}); err != nil {
		return nil, fmt.Errorf("register API routes: %w", err)
	}
	socket := ginadapter.SocketHandler(options.Engine)
	router.GET(basePath+socketRoute, func(ginContext *gin.Context) {
		// The socket's units of work get events of their own (StartUnit), so nothing writes to the
		// upgrade's event after it was emitted (LOG-008).
		ginContext.Request = ginContext.Request.WithContext(wideevent.NewContext(ginContext.Request.Context(), nil))
		socket(ginContext)
	})

	web.RegisterUI(router, options.DevMode)
	return &Server{Engine: router, httpServer: newHTTPServer(options.Port, router), health: options.Health, drainDelay: options.DrainDelay}, nil
}

// contentSecurityPolicy admits only the UI's own files: the built UI has no inline script or style
// attribute, the socket is same-origin ('self' covers ws and wss), and no other site may frame it.
const contentSecurityPolicy = "default-src 'self'; base-uri 'self'; object-src 'none'; form-action 'self'; frame-ancestors 'none'"

// securityHeaders sets the browser hardening on every answer, the UI's and the API's.
func securityHeaders(ginContext *gin.Context) {
	header := ginContext.Writer.Header()
	header.Set("Content-Security-Policy", contentSecurityPolicy)
	header.Set("X-Frame-Options", "DENY") // frame-ancestors for browsers without CSP level 2
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "same-origin")
	ginContext.Next()
}

// refuseCrossSite answers an API request a browser marks as sent by another site with 403: a top-level
// navigation from a foreign page carries the session cookie (SameSite Lax), and the API's GETs run restic.
// Clients that are no browser send no Sec-Fetch-Site and pass. The socket checks its Origin itself.
func refuseCrossSite(ginContext *gin.Context) {
	if ginContext.GetHeader("Sec-Fetch-Site") == "cross-site" {
		ginContext.AbortWithStatusJSON(http.StatusForbidden, livewire.ErrorBody{Code: livewire.CodeForbidden, Message: "cross-site requests are refused"})
		return
	}
	ginContext.Next()
}

// liftWriteDeadline lifts the WriteTimeout for the long reads; every other route keeps it.
func liftWriteDeadline(basePath string) gin.HandlerFunc {
	routes := make([]string, 0, len(longReads))
	for _, route := range longReads {
		routes = append(routes, basePath+route)
	}
	return func(ginContext *gin.Context) {
		if slices.Contains(routes, ginContext.FullPath()) {
			withoutWriteDeadline(ginContext)
			return
		}
		ginContext.Next()
	}
}

func legacyHealthRoute(options *Options) string {
	return options.Engine.Registry().BasePath() + options.HealthEndpoint
}
