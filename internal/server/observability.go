package server

import (
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	wideevent "github.com/govengers/wide-event-logger"
	"github.com/govengers/wide-event-logger/ginadapter"
)

// apiPathPrefixes mark the requests that are always a wide event: the API, the login routes and the
// socket. Everything else is the UI's static assets and SPA routes.
var apiPathPrefixes = []string{"/api/", "/auth/", "/ws"}

// wideEventOptions configures the request event middleware: the liveness alias makes no event, every
// query value but path (the snapshot browser's directory) is redacted, and UI requests are kept only
// when LogUIRequests is set or they failed.
func wideEventOptions(options *ServerOptions) *ginadapter.Options {
	emitter := options.Emitter
	if !options.LogUIRequests {
		emitter = wideevent.SampledEmitter(emitter, wideevent.CompositeSampler(
			wideevent.AlwaysOnError(),
			wideevent.SamplerFunc(isAPIRequestEvent),
		))
	}
	return &ginadapter.Options{
		Emitter:        emitter,
		SkipPaths:      []string{options.ApiBaseUrl + options.HealthEndpoint},
		QueryAllowlist: []string{"path"},
	}
}

func isAPIRequestEvent(we *wideevent.Event) bool {
	for _, field := range we.Fields() {
		if field.Key != wideevent.KeyRequestPath {
			continue
		}
		path, _ := field.Value.(string)
		for _, prefix := range apiPathPrefixes {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		}
		return false
	}
	return false
}

// recovery answers 500 to a panicking handler without printing the request: gin.Recovery would print
// its headers, cookies included, and the wide event already holds the panic and its stack.
func recovery() gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(io.Discard, func(ginContext *gin.Context, _ any) {
		ginContext.AbortWithStatus(http.StatusInternalServerError)
	})
}
