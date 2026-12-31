package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Only fixture tests rewrite the official pinned host to a localhost server.
// The production redirect checker remains active for every redirect.
func fixtureUpdateClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	local, e := url.Parse(server.URL)
	if e != nil {
		t.Fatal(e)
	}
	c := updateClient()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	t.Cleanup(transport.CloseIdleConnections)
	c.Transport = updateRoundTripper(func(req *http.Request) (*http.Response, error) {
		if !allowedUpdateURL(req.URL) {
			t.Errorf("untrusted origin reached transport: %s", req.URL)
			return nil, errors.New("unsafe fixture origin")
		}
		if req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" {
			t.Error("credential leaked into updater")
		}
		r := req.Clone(req.Context())
		u := *req.URL
		u.Scheme = local.Scheme
		u.Host = local.Host
		r.URL = &u
		r.Host = req.URL.Host
		return transport.RoundTrip(r)
	})
	return c
}
func updateFixtureInfo(payload []byte) updateInfo {
	h := sha256.Sum256(payload)
	return updateInfo{Current: version, Latest: "99.0.0", Available: true, Supported: true, Size: int64(len(payload)), SHA256: hex.EncodeToString(h[:])}
}
func updateFixtureRelease(w http.ResponseWriter, u updateInfo) {
	writeJSON(w, 200, githubRelease{Tag: "v" + u.Latest, Assets: []releaseAsset{{Name: "TinyHelper.exe", Size: u.Size, URL: assetURL(u.Latest), Digest: "sha256:" + u.SHA256}}})
}
func partialFixture(w http.ResponseWriter, body []byte, cut int, etag string) {
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.WriteHeader(200)
	w.Write(body[:cut])
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}
func rangeFixture(w http.ResponseWriter, body []byte, start int, etag string) {
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
	w.Header().Set("Content-Length", fmt.Sprint(len(body)-start))
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	w.WriteHeader(206)
	w.Write(body[start:])
}
func fullFixture(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(200)
	w.Write(body)
}
func noUpdateTemps(t *testing.T, dir string) {
	t.Helper()
	files, e := filepath.Glob(filepath.Join(dir, ".tinyhelper-update-*.tmp"))
	if e != nil || len(files) > 0 {
		t.Fatalf("temporary update leaked: %v %v", files, e)
	}
}

func TestUpdaterActualHTTPResumeAndRecovery(t *testing.T) {
	payload := fakePE()
	for i := 512; i < len(payload); i++ {
		payload[i] = byte(i % 251)
	}
	u := updateFixtureInfo(payload)
	cases := []struct {
		name     string
		attempts int
		etag     string
		second   string
	}{
		{"strong etag resume", 2, `"strong-v1"`, "valid"}, {"digest identity resume", 2, "", "valid"}, {"server ignores range", 2, `"strong-v1"`, "full"}, {"etag changed", 3, `"strong-v1"`, "etag-change"}, {"wrong range", 3, `"strong-v1"`, "wrong-range"}, {"range unsatisfiable", 3, `"strong-v1"`, "unsatisfiable"}, {"resume hash mismatch then clean full", 3, "", "bad-content"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				switch n {
				case 1:
					if r.Header.Get("Range") != "" || r.Header.Get("Accept-Encoding") != "identity" {
						t.Error("bad initial request")
					}
					partialFixture(w, payload, 1024, tt.etag)
				case 2:
					if r.Header.Get("Range") != "bytes=1024-" || r.Header.Get("If-Range") != tt.etag {
						t.Errorf("bad resume headers: %q %q", r.Header.Get("Range"), r.Header.Get("If-Range"))
					}
					switch tt.second {
					case "valid":
						rangeFixture(w, payload, 1024, tt.etag)
					case "full":
						fullFixture(w, payload)
					case "etag-change":
						rangeFixture(w, payload, 1024, `"new-v2"`)
					case "wrong-range":
						rangeFixture(w, payload, 1025, tt.etag)
					case "unsatisfiable":
						w.WriteHeader(416)
					case "bad-content":
						bad := append([]byte(nil), payload...)
						bad[2048] ^= 1
						rangeFixture(w, bad, 1024, tt.etag)
					}
				case 3:
					if r.Header.Get("Range") != "" || r.Header.Get("If-Range") != "" {
						t.Error("unsafe fallback not reset to full")
					}
					fullFixture(w, payload)
				default:
					t.Error("unexpected retry")
					w.WriteHeader(500)
				}
			}))
			defer up.Close()
			dir := t.TempDir()
			target := filepath.Join(dir, "TinyHelper.exe")
			old := []byte("verified old app")
			if e := os.WriteFile(target, old, 0600); e != nil {
				t.Fatal(e)
			}
			var progress []updateProgress
			name, e := stageUpdateProgress(context.Background(), fixtureUpdateClient(t, up), target, u, func(p updateProgress) { progress = append(progress, p) })
			if e != nil {
				t.Fatal(e)
			}
			if calls.Load() != int32(tt.attempts) {
				t.Fatalf("calls=%d want=%d", calls.Load(), tt.attempts)
			}
			if got, e := os.ReadFile(name); e != nil || !bytes.Equal(got, payload) {
				t.Fatal("reassembled bytes differ")
			}
			if got, e := os.ReadFile(target); e != nil || !bytes.Equal(got, old) {
				t.Fatal("old EXE changed")
			}
			_ = os.Remove(name)
			noUpdateTemps(t, dir)
			resumed, verified, retry := false, false, false
			for _, p := range progress {
				if p.Received < 0 || p.Received > p.Total {
					t.Fatal("invalid progress")
				}
				if p.Resuming && p.Received > 0 {
					resumed = true
				}
				if p.Phase == "retrying" {
					retry = true
				}
				if p.Phase == "verifying" && p.Received == u.Size {
					verified = true
				}
			}
			if !resumed || !verified || !retry {
				t.Fatalf("missing actual resume/verification progress: %+v", progress)
			}
		})
	}
}
func TestUpdaterActualHTTPRejectsIntegrityAndUntrustedRedirect(t *testing.T) {
	payload := fakePE()
	u := updateFixtureInfo(payload)
	bad := append([]byte(nil), payload...)
	bad[2048] ^= 1
	cases := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{"hash mismatch", func(w http.ResponseWriter, r *http.Request) { fullFixture(w, bad) }},
		{"HTML body", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fullFixture(w, payload)
		}},
		{"wrong length", func(w http.ResponseWriter, r *http.Request) { fullFixture(w, payload[:100]) }},
		{"unsolicited partial", func(w http.ResponseWriter, r *http.Request) { rangeFixture(w, payload, 1, "") }},
		{"untrusted redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://github.com.evil.test/file.exe", 302)
		}},
		{"insecure redirect", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://github.com/file.exe", 302) }},
		{"other official path", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://github.com/other-user/release.exe", 302)
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); tt.handler(w, r) }))
			defer up.Close()
			dir := t.TempDir()
			target := filepath.Join(dir, "TinyHelper.exe")
			old := []byte("original")
			_ = os.WriteFile(target, old, 0600)
			name, e := stageUpdate(context.Background(), fixtureUpdateClient(t, up), target, u)
			if e == nil || name != "" || updateErrorInfo(e).code != "integrity" || calls.Load() != 1 {
				t.Fatalf("invalid asset accepted/retried: %q %v calls=%d", name, e, calls.Load())
			}
			noUpdateTemps(t, dir)
			if got, _ := os.ReadFile(target); !bytes.Equal(got, old) {
				t.Fatal("old EXE replaced")
			}
		})
	}
}
func TestUpdaterRetryBudgetAndStorageFailure(t *testing.T) {
	payload := fakePE()
	u := updateFixtureInfo(payload)
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer up.Close()
	dir := t.TempDir()
	_, e := stageUpdate(context.Background(), fixtureUpdateClient(t, up), filepath.Join(dir, "missing", "TinyHelper.exe"), u)
	if e == nil || updateErrorInfo(e).code != "local_io" || calls.Load() != 0 {
		t.Fatalf("local disk error retried/requested: %v %d", e, calls.Load())
	}
	_, e = stageUpdate(context.Background(), fixtureUpdateClient(t, up), filepath.Join(dir, "TinyHelper.exe"), u)
	if e == nil || calls.Load() != updateAttempts {
		t.Fatalf("retry budget not bounded: %v %d", e, calls.Load())
	}
	noUpdateTemps(t, dir)
	// Linux's /dev/full deterministically returns ENOSPC without filling a disk;
	// the same writer.err path in stageUpdate treats write failures as local IO.
	if f, e := os.OpenFile("/dev/full", os.O_WRONLY, 0600); e == nil {
		defer f.Close()
		var received int64
		w := &updateWriter{file: f, received: &received}
		_, e = w.Write([]byte("test"))
		if e == nil || w.err == nil || received != 0 {
			t.Fatal("write failure not detected")
		}
	}
}
func TestUpdaterMetadataRetryRateLimitAndOrigin(t *testing.T) {
	u := updateFixtureInfo(fakePE())
	for _, name := range []string{"transient", "rate limited", "forbidden", "wrong redirect", "invalid metadata"} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				switch name {
				case "transient":
					if n == 1 {
						w.WriteHeader(502)
						return
					}
					updateFixtureRelease(w, u)
				case "rate limited":
					w.Header().Set("X-RateLimit-Remaining", "0")
					w.Header().Set("Retry-After", "120")
					w.WriteHeader(403)
				case "forbidden":
					w.WriteHeader(403)
				case "wrong redirect":
					http.Redirect(w, r, "https://api.github.com/repos/other/releases/latest", 302)
				case "invalid metadata":
					io.WriteString(w, "<html>gateway error</html>")
				}
			}))
			defer up.Close()
			got, e := fetchLatestUpdate(context.Background(), fixtureUpdateClient(t, up))
			if name == "transient" {
				if e != nil || got.SHA256 != u.SHA256 || calls.Load() != 2 {
					t.Fatalf("metadata retry failed: %+v %v", got, e)
				}
				return
			}
			if e == nil || calls.Load() != 1 {
				t.Fatalf("invalid metadata accepted/retried: %v %d", e, calls.Load())
			}
			ue := updateErrorInfo(e)
			if name == "rate limited" && (ue.code != "rate_limited" || ue.retryAfter < 120*time.Second) {
				t.Fatal("rate limit not distinguished")
			}
			if (name == "wrong redirect" || name == "invalid metadata") && ue.code != "integrity" {
				t.Fatalf("bad integrity code %s", ue.code)
			}
		})
	}
}

func updateGETLocal(t *testing.T, s *httptest.Server, a *App, path string, code int, out any) {
	t.Helper()
	req, _ := http.NewRequest("GET", s.URL+path, nil)
	req.Header.Set("X-Tiny-Token", a.token)
	r, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	if r.StatusCode != code {
		t.Fatalf("%s status=%d body=%s", path, r.StatusCode, b)
	}
	if out != nil {
		if e = json.Unmarshal(b, out); e != nil {
			t.Fatal(e)
		}
	}
}
func updateLocalApp(t *testing.T, up *httptest.Server, target string, launch func(updatePlan) error) (*App, *httptest.Server) {
	t.Helper()
	a := newApp()
	if e := a.loadStore(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	a.canUpdate = true
	a.updateRuntime = &updateRuntime{Client: func() *http.Client { return fixtureUpdateClient(t, up) }, Target: func() (string, error) { return target, nil }, Launch: launch}
	s := httptest.NewServer(a.handler())
	t.Cleanup(s.Close)
	return a, s
}
func TestUpdaterActualCheckApplyCacheAndVerifiedNativeHandoff(t *testing.T) {
	payload := fakePE()
	u := updateFixtureInfo(payload)
	var meta, asset atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "api.github.com" {
			meta.Add(1)
			updateFixtureRelease(w, u)
			return
		}
		if r.Host == "github.com" {
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/fixture?signature=test", 302)
			return
		}
		n := asset.Add(1)
		if n == 1 {
			partialFixture(w, payload, 1024, `"fixture"`)
		} else {
			if r.Header.Get("Range") != "bytes=1024-" || r.Header.Get("If-Range") != `"fixture"` {
				t.Error("redirect lost resume semantics")
			}
			rangeFixture(w, payload, 1024, `"fixture"`)
		}
	}))
	defer up.Close()
	dir := t.TempDir()
	target := filepath.Join(dir, "TinyHelper.exe")
	old := []byte("existing verified binary")
	_ = os.WriteFile(target, old, 0600)
	launched := make(chan updatePlan, 1)
	a, s := updateLocalApp(t, up, target, func(p updatePlan) error {
		// EvalSymlinks may expand Windows 8.3 aliases or canonicalize case.
		// Require the actual same target file, not a platform-specific path spelling.
		wantTarget, wantErr := os.Stat(target)
		gotTarget, gotErr := os.Stat(p.Target)
		if p.Expected != u.SHA256 || p.Version != u.Latest || wantErr != nil || gotErr != nil || !os.SameFile(wantTarget, gotTarget) {
			t.Errorf("wrong native plan: expected target %q; actual target %q, stat errors %v / %v", target, p.Target, wantErr, gotErr)
		}
		if got, _ := os.ReadFile(target); !bytes.Equal(got, old) {
			t.Error("old binary was modified prior to native handoff")
		}
		if e := validateDownloadedUpdate(p.Stage, u); e != nil {
			t.Error(e)
		}
		launched <- p
		return nil
	})
	var got updateInfo
	updateGETLocal(t, s, a, "/api/update/check", 200, &got)
	if got.SHA256 != u.SHA256 {
		t.Fatal("incorrect manifest")
	}
	body := map[string]any{"confirm": true, "version": u.Latest, "sha256": u.SHA256, "requestID": "fixture-success"}
	var result map[string]bool
	onboardPost(t, s, a, "/api/update/apply", body, 200, &result)
	if !result["restarting"] || meta.Load() != 1 || asset.Load() != 2 {
		t.Fatalf("handoff/digest/cache failed: %+v metadata=%d asset=%d", result, meta.Load(), asset.Load())
	}
	p := <-launched
	_ = os.Remove(p.Stage)
	noUpdateTemps(t, dir)
	var progress updateProgress
	updateGETLocal(t, s, a, "/api/update/progress", 200, &progress)
	if progress.Phase != "restarting" || progress.Cancellable || progress.RequestID != "fixture-success" {
		t.Fatalf("wrong final progress %+v", progress)
	}
	var cancelled map[string]bool
	onboardPost(t, s, a, "/api/update/cancel", map[string]string{"requestID": "fixture-success"}, 200, &cancelled)
	if cancelled["cancelled"] {
		t.Fatal("cancelled after native handoff")
	}
}
func TestUpdaterActualCancelDuringDownloadPreservesOldEXE(t *testing.T) {
	payload := fakePE()
	u := updateFixtureInfo(payload)
	started := make(chan struct{})
	var launches atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "api.github.com" {
			updateFixtureRelease(w, u)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(payload)))
		w.WriteHeader(200)
		w.Write(payload[:1024])
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
	}))
	defer up.Close()
	dir := t.TempDir()
	target := filepath.Join(dir, "TinyHelper.exe")
	old := []byte("old verified version")
	_ = os.WriteFile(target, old, 0600)
	a, s := updateLocalApp(t, up, target, func(updatePlan) error { launches.Add(1); return nil })
	body := map[string]any{"confirm": true, "version": u.Latest, "sha256": u.SHA256, "requestID": "fixture-cancel"}
	done := make(chan int, 1)
	go func() {
		r := postLocal(t, s, a, "/api/update/apply", body)
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), `"code":"cancelled"`) {
			t.Errorf("wrong cancel response: %s", b)
		}
		done <- r.StatusCode
	}()
	<-started
	var p updateProgress
	deadline := time.Now().Add(time.Second)
	for {
		updateGETLocal(t, s, a, "/api/update/progress", 200, &p)
		if p.Received > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual progress not observed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !p.Active || !p.Cancellable || p.RequestID != "fixture-cancel" || p.Total != u.Size {
		t.Fatalf("bad live progress %+v", p)
	}
	var result map[string]bool
	onboardPost(t, s, a, "/api/update/cancel", map[string]string{"requestID": "stale-id"}, 200, &result)
	if result["cancelled"] {
		t.Fatal("stale cancellation allowed")
	}
	onboardPost(t, s, a, "/api/update/cancel", map[string]string{"requestID": "fixture-cancel"}, 200, &result)
	if !result["cancelled"] {
		t.Fatal("could not cancel active download")
	}
	select {
	case status := <-done:
		if status != 409 {
			t.Fatal(status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not stop download")
	}
	if launches.Load() != 0 {
		t.Fatal("launch after cancellation")
	}
	updateGETLocal(t, s, a, "/api/update/progress", 200, &p)
	if p.Active || p.Cancellable || p.Phase != "cancelled" {
		t.Fatalf("bad cancel progress %+v", p)
	}
	noUpdateTemps(t, dir)
	if got, _ := os.ReadFile(target); !bytes.Equal(got, old) {
		t.Fatal("cancel changed old EXE")
	}
	a.mu.Lock()
	busy := a.busy
	a.mu.Unlock()
	if busy {
		t.Fatal("cancel did not release app")
	}
}
