// Copyright Contributors to the kubeadp project

package ui

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
)

// distRootFile returns the name of a regular file at the root of the
// embedded dist directory (index.html in the CI stub build, plus more in a
// production build).
func distRootFile(t *testing.T) (name string, content []byte) {
	t.Helper()
	entries, err := fs.ReadDir(staticFiles, "dist")
	if err != nil {
		t.Fatalf("read embedded dist: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := fs.ReadFile(staticFiles, "dist/"+e.Name())
		if err != nil {
			t.Fatalf("read embedded %s: %v", e.Name(), err)
		}
		return e.Name(), b
	}
	t.Fatal("no regular files in embedded dist")
	return "", nil
}

// http.FileServer redirects a request for "…/index.html" to the directory
// (301, no body); any other file at the dist root is served directly. The CI
// stub build contains index.html only, a production build may contain more.
func rootFileStatus(file string) int {
	if file == "index.html" {
		return http.StatusMovedPermanently
	}
	return http.StatusOK
}

func rootFileBody(file, wantBody string) string {
	if file == "index.html" {
		return ""
	}
	return wantBody
}

func rootFileLocation(file string) string {
	if file == "index.html" {
		return "./"
	}
	return ""
}

func TestHandlerServesUI(t *testing.T) {
	file, want := distRootFile(t)
	wantBody := string(want)

	cases := []struct {
		name     string
		baseURL  string
		path     string
		status   int
		body     string
		location string
	}{
		{"root without base", "", "/", http.StatusOK, wantBody, ""},
		{"root file without base", "", "/" + file, rootFileStatus(file), rootFileBody(file, wantBody), rootFileLocation(file)},
		{"spa route without base", "", "/agents", http.StatusOK, wantBody, ""},
		{"root with base", "/kubeadp", "/kubeadp/", http.StatusOK, wantBody, ""},
		{"root without slash with base", "/kubeadp", "/kubeadp", http.StatusOK, wantBody, ""},
		{"root file with base", "/kubeadp", "/kubeadp/" + file, rootFileStatus(file), rootFileBody(file, wantBody), rootFileLocation(file)},
		{"spa route with base", "/kubeadp", "/kubeadp/agents", http.StatusOK, wantBody, ""},
		// API paths are served by the operator API router in production; the
		// static handler must not rewrite them to index.html.
		{"api path is not rewritten", "", "/api/v1/unknown", http.StatusNotFound, "404 page not found\n", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := Handler(tc.baseURL)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("GET %s (base %q): status = %d, want %d", tc.path, tc.baseURL, rec.Code, tc.status)
			}
			if tc.location != "" && rec.Header().Get("Location") != tc.location {
				t.Fatalf("GET %s (base %q): Location = %q, want %q", tc.path, tc.baseURL, rec.Header().Get("Location"), tc.location)
			}
			if rec.Body.String() != tc.body {
				t.Fatalf("GET %s (base %q): body does not match the embedded %s", tc.path, tc.baseURL, file)
			}
		})
	}
}

func TestShareHandlerServesIndex(t *testing.T) {
	_, want := distRootFile(t)
	for _, baseURL := range []string{"", "/kubeadp"} {
		t.Run("base="+baseURL, func(t *testing.T) {
			h := ShareHandler(baseURL)
			req := httptest.NewRequest(http.MethodGet, "/s/token123", nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
			}
			if rec.Body.String() != string(want) {
				t.Fatal("share handler did not serve the embedded index.html")
			}
		})
	}
}
