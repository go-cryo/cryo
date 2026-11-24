package web

import (
	"embed"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
)

//go:embed all:html
var webRoot embed.FS

// RegisterUI serves the embedded UI for every path no route matched. In development the UI dev server
// runs in front and proxies the API to this server (DEP-001).
func RegisterUI(engine *gin.Engine, devMode bool) {
	if !devMode {
		engine.Use(CacheControlMiddleware)
	}
	engine.Use(GetEmbeddedFileHandler())
}

func GetEmbeddedFileHandler() gin.HandlerFunc {
	sub, err := fs.Sub(webRoot, "html")
	if err != nil {
		log.Panic().Err(err).Msg("error getting subdirectory for webRoot")
	}

	readFile := func(path string) ([]byte, error) {
		path = strings.TrimPrefix(path, "/")
		file, err := sub.Open(path)
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(file)
		if err != nil {
			return nil, err
		}
		return data, nil
	}

	indexFileData, err := readFile("index.html")
	if err != nil {
		log.Panic().Err(err).Msg("error reading index.html")
	}

	return gin.HandlerFunc(func(c *gin.Context) {
		// Skip API, websocket, and auth routes
		if strings.HasPrefix(c.Request.URL.Path, "/api/") || strings.HasPrefix(c.Request.URL.Path, "/ws") || strings.HasPrefix(c.Request.URL.Path, "/auth/") {
			c.Next()
			return
		}

		_, err := readFile(c.Request.URL.Path)
		if err != nil {
			log.Trace().Msgf("'%s' not found as file, serving '/index.html", c.Request.URL.Path)
			c.Data(http.StatusOK, "text/html", indexFileData)
			c.Done()
			return
		}

		http.FileServer(http.FS(sub)).ServeHTTP(c.Writer, c.Request)
		c.Done()
	})
}

func CacheControlMiddleware(c *gin.Context) {
	c.Writer.Header().Set("Cache-Control", "public, max-age=86400")
	c.Next()
}
