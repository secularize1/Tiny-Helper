package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func reviewStatus(t *testing.T, local *httptest.Server, token, id string, want int) []byte {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"id": id})
	req, e := http.NewRequest(http.MethodPost, local.URL+"/api/approval-review", bytes.NewReader(raw))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("X-Tiny-Token", token)
	}
	res, e := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	body, e := io.ReadAll(res.Body)
	if e != nil {
		t.Fatal(e)
	}
	if res.StatusCode != want {
		t.Fatalf("review HTTP %d, want %d", res.StatusCode, want)
	}
	return body
}

func TestPendingReviewExactLongCandidateThroughActualRun(t *testing.T) {
	for _, tc := range []string{"create-denied", "edit-approved", "edit-changed-while-pending", "edit-cancelled", "edit-expired"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "style.css")
			const untouched = "/* synthetic untouched marker ACTUAL_OLD_NOT_SENT_TO_PROVIDER_6fb1 */\r\n"
			created := tc == "create-denied"
			oldBlock := ".card{color:red; /* " + strings.Repeat("旧实际文本", 1500) + " */}\r\n"
			newBlock := ".card{color:blue; /* " + strings.Repeat("新真实候选", 1500) + " */}\r\n"
			before := untouched + strings.Repeat("/* unchanged local data */\r\n", 3000) + oldBlock + "/* no final newline */"
			after := strings.Replace(before, oldBlock, newBlock, 1)
			name := "edit_file"
			var args map[string]string
			if created {
				before = ""
				after = strings.Repeat(".tile{display:grid;gap:8px;} /* 新增 */\r\n", 1000) + "/* no final newline */"
				name = "write_file"
				args = map[string]string{"path": "style.css", "text": after}
			} else {
				if e := os.WriteFile(path, []byte(before), 0600); e != nil {
					t.Fatal(e)
				}
				args = map[string]string{"path": "style.css", "old": oldBlock, "new": newBlock}
			}
			argBytes, _ := json.Marshal(args)
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, e := io.ReadAll(r.Body)
				if e != nil {
					t.Error(e)
					w.WriteHeader(500)
					return
				}
				// The unchanged bytes are only in the local exact candidate. This
				// proves the new review accessor does not send them to the provider.
				if strings.Contains(string(raw), "ACTUAL_OLD_NOT_SENT_TO_PROVIDER_6fb1") {
					t.Error("complete approval candidate leaked in provider request")
				}
				if calls.Add(1) == 1 {
					contractTool(w, "change", string(argBytes), name)
					return
				}
				sendSSE(w, `{"choices":[{"delta":{"content":"Done checking."},"finish_reason":"stop"}]}`)
			}))
			defer provider.Close()
			a := newApp()
			if e := a.loadStore(filepath.Join(root, "app-data")); e != nil {
				t.Fatal(e)
			}
			local := httptest.NewServer(a.handler())
			defer local.Close()
			cfg := testAgentConfig(provider.URL, root, "native")
			cfg.AllowEdits = false
			cfg.Context = 262144
			cfg.Output = 32768
			body, _ := json.Marshal(RunInput{Config: cfg, Prompt: "Modify style.css as specified.", RequestID: "fixture-review-run"})
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, local.URL+"/api/run", bytes.NewReader(body))
			req.Header.Set("X-Tiny-Token", a.token)
			res, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Fatal(e)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatalf("run HTTP %d", res.StatusCode)
			}
			scan := bufio.NewScanner(res.Body)
			var approvedID string
			changes, approvals := 0, 0
			for scan.Scan() {
				var event Event
				if e = json.Unmarshal(scan.Bytes(), &event); e != nil {
					t.Fatal(e)
				}
				if event.Kind == "file_change" {
					changes++
				}
				if event.Kind != "approval" {
					continue
				}
				approvals++
				if !event.ReviewAvailable || event.ID == "" || !strings.Contains(event.Text, "预览已截断") {
					t.Fatalf("missing live long review capability: %s", event.Kind)
				}
				approvedID = event.ID
				if created {
					if _, e = os.Stat(path); !os.IsNotExist(e) {
						t.Fatal("new file appeared before approval")
					}
				} else {
					data, _ := os.ReadFile(path)
					if string(data) != before {
						t.Fatal("old bytes changed before approval")
					}
				}
				// Wrong/local-session token and unknown ID must not expose data.
				reviewStatus(t, local, "", event.ID, 401)
				reviewStatus(t, local, "bad-token", event.ID, 401)
				reviewStatus(t, local, a.token, "unknown-id", 404)
				raw := reviewStatus(t, local, a.token, event.ID, 200)
				var candidate FileApprovalReview
				if e = json.Unmarshal(raw, &candidate); e != nil {
					t.Fatal(e)
				}
				if candidate.Path != "style.css" || candidate.Before != before || candidate.After != after || candidate.Created != created {
					t.Fatal("approval review did not return exact candidate")
				}
				// Unauthorized caller-supplied path is ignored; only the exact ID
				// determines which candidate can be retrieved.
				diverted := postLocal(t, local, a, "/api/approval-review", map[string]string{"id": "unknown-id", "path": path})
				if diverted.StatusCode != 404 {
					t.Fatal("caller-supplied path allowed")
				}
				diverted.Body.Close()
				// Run/chat scoping still rejects a stale pending ID, even if the
				// map entry exists. Mutate only test app's state while it waits.
				a.mu.Lock()
				runID := a.runID
				chatID := a.state.Active
				a.runID = "other-run"
				a.mu.Unlock()
				reviewStatus(t, local, a.token, event.ID, 404)
				a.mu.Lock()
				a.runID = runID
				a.state.Active = "other-chat"
				a.mu.Unlock()
				reviewStatus(t, local, a.token, event.ID, 404)
				a.mu.Lock()
				a.state.Active = chatID
				a.mu.Unlock()
				if tc == "edit-expired" {
					a.mu.Lock()
					r := a.pendingReviews[event.ID]
					r.deadline = time.Now().Add(-time.Second)
					a.pendingReviews[event.ID] = r
					a.mu.Unlock()
					reviewStatus(t, local, a.token, event.ID, 404)
				}
				if tc == "edit-changed-while-pending" {
					if e = os.WriteFile(path, []byte(before+"\r\n/* independent modification */"), 0600); e != nil {
						t.Fatal(e)
					}
				}
				if tc == "edit-cancelled" || tc == "edit-expired" {
					stop := postLocal(t, local, a, "/api/stop", map[string]string{"requestID": "fixture-review-run"})
					if stop.StatusCode != 200 {
						t.Fatal(stop.Status)
					}
					stop.Body.Close()
				} else {
					allow := tc == "edit-approved" || tc == "edit-changed-while-pending"
					decision := postLocal(t, local, a, "/api/approve", map[string]any{"id": event.ID, "allow": allow})
					if decision.StatusCode != 200 {
						t.Fatal(decision.Status)
					}
					decision.Body.Close()
				}
				// Review availability ends immediately, before the model's next turn.
				reviewStatus(t, local, a.token, event.ID, 404)
			}
			if e := scan.Err(); e != nil {
				t.Fatal(e)
			}
			if approvals != 1 {
				t.Fatalf("approval count %d", approvals)
			}
			reviewStatus(t, local, a.token, approvedID, 404)
			a.mu.Lock()
			if len(a.pendingReviews) != 0 || len(a.pending) != 0 {
				a.mu.Unlock()
				t.Fatal("pending review retained after task")
			}
			for _, event := range a.activeLocked().Events {
				if event.Kind == "approval_history" && (event.ID != "" || event.ReviewAvailable) {
					a.mu.Unlock()
					t.Fatal("ephemeral review capability persisted")
				}
			}
			storePath := a.storePath
			a.mu.Unlock()
			disk, _ := os.ReadFile(storePath)
			if bytes.Contains(disk, []byte("reviewAvailable")) || bytes.Contains(disk, []byte("ACTUAL_OLD_NOT_SENT_TO_PROVIDER_6fb1")) {
				t.Fatal("exact approval candidate or capability persisted")
			}
			if created {
				if _, e := os.Stat(path); !os.IsNotExist(e) || changes != 0 {
					t.Fatal("denied create wrote file")
				}
				return
			}
			want := before
			if tc == "edit-approved" {
				want = after
				if changes != 1 {
					t.Fatalf("approved changes=%d", changes)
				}
			} else if changes != 0 {
				t.Fatal("unapproved or changed-target mutation")
			}
			if tc == "edit-changed-while-pending" {
				want = before + "\r\n/* independent modification */"
			}
			data, e := os.ReadFile(path)
			if e != nil || string(data) != want {
				t.Fatal("approval or stale-byte protection failed")
			}
		})
	}
}

func TestCommandApprovalHasNoReviewAndOversizedCandidateRejected(t *testing.T) {
	a := newApp()
	a.mu.Lock()
	a.busy = true
	a.runID = "fixture"
	a.mu.Unlock()
	local := httptest.NewServer(a.handler())
	defer local.Close()
	candidate := FileApprovalReview{Path: "style.css", Before: "old", After: "new"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := false
	allowed := a.approvalWithReview(ctx, func(event Event) {
		seen = true
		if event.ReviewAvailable {
			t.Error("command unexpectedly advertised file review")
		}
		reviewStatus(t, local, a.token, event.ID, 404)
		cancel()
	}, "run", ".", "echo approved", &candidate)
	if !seen || allowed {
		t.Fatal("wrong command approval result")
	}
	a.mu.Lock()
	if len(a.pendingReviews) != 0 {
		a.mu.Unlock()
		t.Fatal("command stored review")
	}
	a.pending["too-large"] = make(chan Decision, 1)
	oversized := FileApprovalReview{Path: "style.css", After: strings.Repeat("x", (2<<20)+1)}
	got := a.registerPendingReviewLocked(context.Background(), "too-large", "write", time.Now().Add(time.Minute), &oversized)
	delete(a.pending, "too-large")
	a.mu.Unlock()
	if got {
		t.Fatal("excessive review candidate accepted")
	}
	reviewStatus(t, local, a.token, "too-large", 404)
}

func TestPendingReviewTimeoutActuallyRemovesCandidate(t *testing.T) {
	a := newApp()
	a.mu.Lock()
	a.busy = true
	a.runID = "fixture"
	a.mu.Unlock()
	local := httptest.NewServer(a.handler())
	defer local.Close()
	var pendingID string
	candidate := FileApprovalReview{Path: "style.css", Before: "old", After: "new"}
	if a.approvalWithReviewTimeout(context.Background(), func(event Event) {
		if !event.ReviewAvailable {
			t.Error("missing review before timeout")
		}
		pendingID = event.ID
	}, "edit", "style.css", "preview", &candidate, 25*time.Millisecond) {
		t.Fatal("expired review allowed mutation")
	}
	if pendingID == "" {
		t.Fatal("approval never emitted")
	}
	reviewStatus(t, local, a.token, pendingID, 404)
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.pending) != 0 || len(a.pendingReviews) != 0 {
		t.Fatal("timeout retained a candidate")
	}
}
