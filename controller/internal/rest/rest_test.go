package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/JSP-IT/distributed-ai-framework/api"
)

// The document and the code must have the same operations with the same roles.
func TestTheOpenAPIDocumentMatchesTheRoutes(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Role string `json:"x-role"`
		}
	}
	if err := json.Unmarshal(api.OpenAPI, &doc); err != nil {
		t.Fatal(err)
	}
	documented := map[string]string{}
	for path, ops := range doc.Paths {
		for method, op := range ops {
			if op.Role == "" {
				op.Role = Public
			}
			documented[strings.ToUpper(method)+" "+path] = op.Role
		}
	}
	for _, r := range (&Server{}).routes() {
		key := r.Method + " " + r.Path
		if role, ok := documented[key]; !ok || role != r.Role {
			t.Errorf("%s: the code says %q and the document %q", key, r.Role, role)
		}
		delete(documented, key)
	}
	for key := range documented {
		t.Errorf("%s is only in the document", key)
	}
}

func TestConsoleFiles(t *testing.T) {
	h := consoleHandler(fstest.MapFS{"index.html": {Data: []byte("<!doctype html>")}, "assets/app-1.js": {Data: []byte("1")}, "favicon.svg": {Data: []byte("<svg/>")}, ".gitkeep": {}})
	for _, c := range []struct {
		method, path string
		code         int
		body, cache  string
	}{
		{"GET", "/", 200, "<!doctype html>", "no-cache"},
		{"GET", "/jobs/1", 200, "<!doctype html>", "no-cache"},
		{"GET", "/index.html", 404, "", ""},
		{"GET", "/assets/app-1.js", 200, "1", "public, max-age=31536000, immutable"},
		{"GET", "/assets/old.js", 404, "", ""},
		{"GET", "/old.svg", 404, "", ""},
		{"GET", "/workloads/text.summarize/1.0.0", 200, "<!doctype html>", "no-cache"},
		{"GET", "/favicon.svg", 200, "<svg/>", ""},
		{"GET", "/.gitkeep", 404, "", ""},
		{"POST", "/", 405, "", ""},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(c.method, c.path, nil))
		if w.Code != c.code || (c.body != "" && w.Body.String() != c.body) || w.Header().Get("Cache-Control") != c.cache {
			t.Errorf("%s %s: %d %q %q", c.method, c.path, w.Code, w.Body, w.Header().Get("Cache-Control"))
		}
	}
	w := httptest.NewRecorder()
	consoleHandler(fstest.MapFS{}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != 404 || !strings.Contains(w.Body.String(), "npm run build") {
		t.Error(w.Code, w.Body)
	}
}
