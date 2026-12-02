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
	htmlFiles, err := fs.Sub(webRoot, "html")
	if err != nil {
		log.Panic().Err(err).Msg("error getting subdirectory for webRoot")
	}
	fileCacheControl := "public, max-age=86400" // the assets' names carry their hash
	if devMode {
		fileCacheControl = ""
	}
	handler, err := newHandler(htmlFiles, fileCacheControl)
	if err != nil {
		log.Panic().Err(err).Msg("error reading index.html")
	}
	engine.Use(handler)
}

// newHandler serves the files of root, the app shell (index.html) for the app's routes and 404 for a
// missing asset: a path under /assets/ or a top-level path with an extension (DEP-001). The app's routes
// are extensionless at the top level, deeper segments are object names and may contain dots. A file
// answers with fileCacheControl as its Cache-Control header; empty sets none.
func newHandler(root fs.FS, fileCacheControl string) (gin.HandlerFunc, error) {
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

		if servesFile(root, requestPath) {
			if fileCacheControl != "" {
				ginContext.Header("Cache-Control", fileCacheControl)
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

// servesFile reports whether requestPath is a file of root other than the shell, which every app route
// answers with.
func servesFile(root fs.FS, requestPath string) bool {
	if requestPath == "/index.html" {
		return false
	}
	info, err := fs.Stat(root, strings.TrimPrefix(requestPath, "/"))
	return err == nil && !info.IsDir()
}
