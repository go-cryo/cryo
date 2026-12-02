package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestHandlerServesFilesTheShellAndMissingAssetsAs404(t *testing.T) {
	gin.SetMode(gin.TestMode)
	root := fstest.MapFS{
		"index.html":        {Data: []byte("<html>shell</html>")},
		"favicon.ico":       {Data: []byte("icon")},
		"assets/app-abc.js": {Data: []byte("js")},
		"icons/192.png":     {Data: []byte("png")},
	}
	handler, err := newHandler(root, "public, max-age=86400")
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	engine.GET("/api/v1/hosts", func(ginContext *gin.Context) { ginContext.String(http.StatusOK, "api") })
	engine.Use(handler)

	cases := []struct {
		path, wantBody, wantCache string
		wantStatus                int
	}{
		{"/", "<html>shell</html>", "no-cache", http.StatusOK},
		{"/index.html", "<html>shell</html>", "no-cache", http.StatusOK},
		{"/hosts", "<html>shell</html>", "no-cache", http.StatusOK},
		{"/hosts/default/backup.host", "<html>shell</html>", "no-cache", http.StatusOK},
		{"/assets/app-abc.js", "js", "public, max-age=86400", http.StatusOK},
		{"/favicon.ico", "icon", "public, max-age=86400", http.StatusOK},
		{"/icons/192.png", "png", "public, max-age=86400", http.StatusOK},
		{"/assets/app-old.js", "", "", http.StatusNotFound},
		{"/assets/", "", "", http.StatusNotFound},
		{"/manifest.webmanifest", "", "", http.StatusNotFound},
		{"/api/v1/hosts", "api", "", http.StatusOK},
		{"/api/v1/missing", "404 page not found", "", http.StatusNotFound},
		{"/auth/missing", "404 page not found", "", http.StatusNotFound},
	}
	for _, testCase := range cases {
		t.Run(testCase.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, testCase.path, nil))
			if recorder.Code != testCase.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, testCase.wantStatus)
			}
			if testCase.wantBody != "" && recorder.Body.String() != testCase.wantBody {
				t.Errorf("body = %q, want %q", recorder.Body.String(), testCase.wantBody)
			}
			if got := recorder.Header().Get("Cache-Control"); got != testCase.wantCache {
				t.Errorf("Cache-Control = %q, want %q", got, testCase.wantCache)
			}
		})
	}
}

func TestHandlerWithoutCacheSetsNoCacheHeaderOnFiles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler, err := newHandler(fstest.MapFS{"index.html": {Data: []byte("x")}, "favicon.ico": {Data: []byte("i")}}, "")
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	engine.Use(handler)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/favicon.ico", nil))
	if got := recorder.Header().Get("Cache-Control"); got != "" {
		t.Errorf("Cache-Control = %q, want none in development", got)
	}
}

func TestNewHandlerWithoutIndexFails(t *testing.T) {
	if _, err := newHandler(fstest.MapFS{}, "public, max-age=86400"); err == nil {
		t.Fatal("want an error without index.html")
	}
}
