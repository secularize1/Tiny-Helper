package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedLicenseBundle(t *testing.T) {
	entries, err := fs.Glob(licenseFiles, "licenses/*.txt")
	if err != nil || len(entries) != 12 {
		t.Fatalf("expected the current 12 notices: %v, %v", entries, err)
	}
	bundle := licenseBundle()
	own, err := licenseFiles.ReadFile("LICENSE")
	if err != nil || !strings.Contains(bundle, string(own)) || !strings.Contains(bundle, "Tiny Helper (MIT)") {
		t.Fatal("own MIT license missing")
	}
	for _, name := range entries {
		body, err := licenseFiles.ReadFile(name)
		if err != nil || !strings.Contains(bundle, string(body)) || !strings.Contains(bundle, "===== "+strings.TrimPrefix(name, "licenses/")+" =====") {
			t.Fatalf("missing full notice for %s", name)
		}
	}
	a := newApp()
	for _, auth := range []bool{false, true} {
		r := httptest.NewRequest(http.MethodGet, "/api/licenses", nil)
		if auth {
			r.Header.Set("X-Tiny-Token", a.token)
		}
		w := httptest.NewRecorder()
		a.handler().ServeHTTP(w, r)
		if !auth && w.Code != 401 {
			t.Fatal("license endpoint requires local token")
		}
		if auth && (w.Code != 200 || w.Body.String() != bundle || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain")) {
			t.Fatal("license response mismatch")
		}
	}
}
