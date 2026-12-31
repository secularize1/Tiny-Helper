package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseManifestAndOrigin(t *testing.T) {
	hash := strings.Repeat("ab", 32)
	base := githubRelease{Tag: "v0.6.1", Assets: []releaseAsset{{Name: "TinyHelper.exe", Size: 4096, URL: assetURL("0.6.1"), Digest: "sha256:" + hash}}}
	u, e := releaseInfo(base, "0.6.0")
	if e != nil || !u.Available || u.Latest != "0.6.1" || u.SHA256 != hash || u.Size != 4096 {
		t.Fatal(u, e)
	}
	for _, tc := range []struct {
		tag, current string
		available    bool
		valid        bool
	}{
		{"v0.5.9", "0.6.0", false, true}, {"v0.6.0", "0.6.0", false, true}, {"v0.10.0", "0.9.9", true, true},
		{"0.6.1", "0.6.0", false, false}, {"v0.6.1-beta", "0.6.0", false, false}, {"v01.6.1", "0.6.0", false, false},
	} {
		x := base
		x.Tag = tc.tag
		x.Assets = []releaseAsset{{Name: "TinyHelper.exe", Size: 4096, URL: assetURL(strings.TrimPrefix(tc.tag, "v")), Digest: "sha256:" + hash}}
		u, e := releaseInfo(x, tc.current)
		if (e == nil) != tc.valid || e == nil && u.Available != tc.available {
			t.Errorf("%+v: %+v; %v", tc, u, e)
		}
	}
	for _, mut := range []func(*githubRelease){
		func(r *githubRelease) { r.Draft = true },
		func(r *githubRelease) { r.Prerelease = true },
		func(r *githubRelease) { r.Assets = nil },
		func(r *githubRelease) { r.Assets[0].Digest = "sha256:broken" },
		func(r *githubRelease) { r.Assets[0].URL = "https://evil.example/release.exe" },
		func(r *githubRelease) { r.Assets[0].Size = maxUpdateBytes + 1 },
		func(r *githubRelease) { r.Assets = append(r.Assets, r.Assets[0]) },
	} {
		x := base
		x.Assets = append([]releaseAsset(nil), base.Assets...)
		mut(&x)
		if _, e := releaseInfo(x, "0.6.0"); e == nil {
			t.Fatalf("accepted invalid release: %+v", x)
		}
	}
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{releaseAPI, true}, {assetURL("0.6.1"), true}, {"https://release-assets.githubusercontent.com/foo?token=x", true},
		{"http://github.com/a", false}, {"https://github.com.evil.example/a", false}, {"https://evil@github.com/a", false},
		{"https://github.com:1234/a", false}, {"https://github.com/a#x", false},
	} {
		u, _ := url.Parse(tc.raw)
		if allowedUpdateURL(u) != tc.ok {
			t.Errorf("invalid URL decision %s", tc.raw)
		}
	}
}

type updateRoundTripper func(*http.Request) (*http.Response, error)

func (f updateRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fakePE() []byte {
	b := make([]byte, 4096)
	copy(b, "MZ")
	binary.LittleEndian.PutUint32(b[0x3c:], 0x80)
	copy(b[0x80:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(b[0x84:], 0x8664)
	binary.LittleEndian.PutUint16(b[0x94:], 240)
	binary.LittleEndian.PutUint16(b[0x98:], 0x20b)
	binary.LittleEndian.PutUint16(b[0x98+68:], 2)
	binary.LittleEndian.PutUint32(b[0x98+108:], 16)
	return b
}
func TestStageUpdateIntegrityAndCleanup(t *testing.T) {
	payload := fakePE()
	h := sha256.Sum256(payload)
	u := updateInfo{Available: true, Latest: "0.6.1", Size: int64(len(payload)), SHA256: hex.EncodeToString(h[:])}
	makeClient := func(body []byte) *http.Client {
		return &http.Client{Transport: updateRoundTripper(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != assetURL(u.Latest) || r.Header.Get("Authorization") != "" {
				t.Fatalf("unsafe update request %s", r.URL)
			}
			return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}}, nil
		})}
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "Tiny Helper.exe")
	staged, e := stageUpdate(context.Background(), makeClient(payload), target, u)
	if e != nil {
		t.Fatal(e)
	}
	if filepath.Dir(staged) != dir || staged == target {
		t.Fatal("incorrect staging path")
	}
	if got, _ := os.ReadFile(staged); !bytes.Equal(got, payload) {
		t.Fatal("staged bytes differ")
	}
	_ = os.Remove(staged)
	bad := append([]byte(nil), payload...)
	bad[len(bad)-1] = 1
	if _, e = stageUpdate(context.Background(), makeClient(bad), target, u); e == nil {
		t.Fatal("tampered download accepted")
	}
	if got, _ := os.ReadDir(dir); len(got) != 0 {
		t.Fatal("failed download left temp file", got)
	}
	if _, e = stageUpdate(context.Background(), makeClient(payload[:100]), target, u); e == nil {
		t.Fatal("truncated download accepted")
	}
}
func TestUpdateEndpointGateAndReceipt(t *testing.T) {
	a := newApp()
	r := httptest.NewRequest(http.MethodGet, "/api/update/check", nil)
	w := httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("update check unauthorized", w.Code)
	}
	r = httptest.NewRequest(http.MethodGet, "/api/update/check", nil)
	r.Header.Set("X-Tiny-Token", a.token)
	w = httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"supported":false`) {
		t.Fatal(w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodPost, "/api/update/apply", strings.NewReader(`{"confirm":true,"version":"0.6.1","sha256":"invalid"}`))
	r.Header.Set("X-Tiny-Token", a.token)
	w = httptest.NewRecorder()
	a.handler().ServeHTTP(w, r)
	if w.Code != 400 || a.busy {
		t.Fatal("unsupported update allowed", w.Code)
	}
	dir := t.TempDir()
	ready := filepath.Join(dir, ".tinyhelper-ready-"+strings.Repeat("ab", 24))
	if e := validateReceipt(dir, ready); e != nil {
		t.Fatal(e)
	}
	if e := validateReceipt(dir, filepath.Join(dir, "state.json")); e == nil {
		t.Fatal("allowed state override")
	}
	if e := validateReceipt(dir, filepath.Join(filepath.Dir(dir), filepath.Base(ready))); e == nil {
		t.Fatal("allowed out of directory")
	}
	if e := writeUpdateReceipt(ready); e != nil {
		t.Fatal(e)
	}
	if e := writeUpdateReceipt(ready); e == nil {
		t.Fatal("receipt overwrote file")
	}
}
