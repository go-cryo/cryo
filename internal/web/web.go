package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

//go:embed all:html
var webRoot embed.FS

// RegisterUI serves the embedded UI for every path no route matched. In development the UI dev server
// runs in front and proxies the API to this server (DEP-001).
func RegisterUI(engine *gin.Engine, devMode bool) {
	sub, err := fs.Sub(webRoot, "html")
	if err != nil {
		log.Panic().Err(err).Msg("error getting subdirectory for webRoot")
	}
	handler, err := newHandler(sub, !devMode)
	if err != nil {
		log.Panic().Err(err).Msg("error reading index.html")
	}
	engine.Use(handler)
}

// newHandler serves the files of root, the app shell (index.html) for the app's routes and 404 for a
// missing asset: a path under /assets/ or a top-level path with an extension (DEP-001). The app's routes
// are extensionless at the top level, deeper segments are object names and may contain dots.
func newHandler(root fs.FS, cache bool) (gin.HandlerFunc, error) {
	indexFile, err := fs.ReadFile(root, "index.html")
	if err != nil {
		return nil, err
	}
	fileServer := http.FileServer(http.FS(root))

	return func(ginContext *gin.Context) {
		requestPath := ginContext.Request.URL.Path
		// The API (socket included) and the auth routes answer their own 404
		if strings.HasPrefix(requestPath, "/api/") || strings.HasPrefix(requestPath, "/auth/") {
			ginContext.Next()
			return
		}

		if info, err := fs.Stat(root, strings.TrimPrefix(requestPath, "/")); err == nil && !info.IsDir() && requestPath != "/index.html" {
			if cache {
				ginContext.Header("Cache-Control", "public, max-age=86400")
			}
			fileServer.ServeHTTP(ginContext.Writer, ginContext.Request)
			ginContext.Abort()
			return
		}

		missingAsset := strings.HasPrefix(requestPath, "/assets/") || (strings.Count(requestPath, "/") == 1 && path.Ext(requestPath) != "")
		if missingAsset && requestPath != "/index.html" {
			ginContext.AbortWithStatus(http.StatusNotFound)
			return
		}

		// The shell names the hashed assets of the running version: never cached, so an upgrade shows at once
		ginContext.Header("Cache-Control", "no-cache")
		ginContext.Data(http.StatusOK, "text/html; charset=utf-8", indexFile)
		ginContext.Abort()
	}, nil
}
