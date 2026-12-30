package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
