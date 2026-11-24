package server

import (
	"net/http"

	"github.com/gin-gonic/gin"
	telemetrygin "github.com/govengers/telemetry/ginadapter"
)

// registerHealthRoutes mounts the probes before the authentication (LAY-004): liveness at /api/health,
// readiness at /api/ready, and the liveness alias ${API_BASE_URL}${HEALTH_ENDPOINT} that existing probe
// configurations point at, with its old body.
func (s *Server) registerHealthRoutes() {
	telemetrygin.RegisterHealthRoutes(s.Engine, s.Options.Health)
	s.Engine.GET(legacyHealthRoute(s.Options), func(ginContext *gin.Context) {
		ginContext.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
}

func legacyHealthRoute(options *ServerOptions) string {
	return options.ApiBaseUrl + options.HealthEndpoint
}
