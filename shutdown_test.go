package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClosingCancelsPendingApprovalAndDrains(t *testing.T) {
	root := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		args, _ := json.Marshal(ToolArgs{Op: "write", Path: "never.txt", Text: "not approved"})
		reply, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "edit", "type": "function", "function": map[string]string{"name": "workspace", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
		sendSSE(w, string(reply))
	}))
	defer provider.Close()
	a := newApp()
	if err := a.loadStore(filepath.Join(root, "data")); err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(a.handler())
	defer app.Close()
	cfg := Config{BaseURL: provider.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 2, ToolChars: 3000, Timeout: 10}
	body, _ := json.Marshal(RunInput{Config: cfg, Prompt: "write file"})
	request, err := http.NewRequest(http.MethodPost, app.URL+"/api/run", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-Tiny-Token", a.token)
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(res.Body)
		found := false
		for scanner.Scan() {
			if !found && strings.Contains(scanner.Text(), `"kind":"approval"`) {
				found = true
				ready <- true
			}
		}
		if !found {
			ready <- false
		}
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("approval not reached")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("approval timeout")
	}
	a.beginClosing()
	// No new tasks may begin between window close and listener shutdown.
	req := httptest.NewRequest(http.MethodPost, "/api/run", bytes.NewReader(body))
	req.Header.Set("X-Tiny-Token", a.token)
	rr := httptest.NewRecorder()
	a.handler().ServeHTTP(rr, req)
	if rr.Code != 409 {
		t.Fatalf("closing instance accepted task: %d", rr.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := app.Config.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	a.mu.Lock()
	busy, pending, inFlight := a.busy, len(a.pending), a.activeLocked().InFlight
	a.mu.Unlock()
	if busy || pending != 0 || inFlight {
		t.Fatalf("unfinished state: busy=%v pending=%d inFlight=%v", busy, pending, inFlight)
	}
	if _, e := os.Stat(filepath.Join(root, "never.txt")); !os.IsNotExist(e) {
		t.Fatalf("unapproved write occurred: %v", e)
	}
}

func TestLocalConnectionsDrainActiveAndCloseSpeculative(t *testing.T) {
	tracker := &localConnections{}
	handlerEntered := make(chan struct{})
	allowFinish := make(chan struct{})
	server := &http.Server{ConnState: tracker.track, ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(handlerEntered)
		<-allowFinish
		w.Write([]byte("actual request completed"))
	})}
	nl, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer server.Close()
	go server.Serve(nl)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := make(chan string, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+nl.Addr().String(), nil)
		r, e := http.DefaultClient.Do(req)
		if e != nil {
			result <- e.Error()
			return
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		result <- string(b)
	}()
	select {
	case <-handlerEntered:
	case <-ctx.Done():
		t.Fatal("active request not reached")
	}
	idle, e := net.Dial("tcp", nl.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer idle.Close()
	for {
		tracker.mu.Lock()
		n := len(tracker.unused)
		tracker.mu.Unlock()
		if n > 0 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("speculative connection not tracked")
		case <-time.After(10 * time.Millisecond):
		}
	}
	tracker.closeUnused()
	server.SetKeepAlivesEnabled(false)
	go func() { time.Sleep(75 * time.Millisecond); close(allowFinish) }()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	if e = server.Shutdown(shutdownCtx); e != nil {
		t.Fatal("graceful drain failed", e)
	}
	if got := <-result; got != "actual request completed" {
		t.Fatal("active handler interrupted", got)
	}
	_ = idle.SetReadDeadline(time.Now().Add(time.Second))
	if _, e = idle.Read(make([]byte, 1)); e == nil {
		t.Fatal("unused socket was not closed")
	}
}
