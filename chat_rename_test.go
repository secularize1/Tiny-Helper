package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenameChatPersistsWithoutChangingHistory(t *testing.T) {
	a := newApp()
	dir := t.TempDir()
	if err := a.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	chat := a.activeLocked()
	id, updated := chat.ID, chat.Updated
	chat.Events = []Event{{Kind: "user", Text: "original task"}}
	chat.History = []Message{{Role: "user", Content: "original task"}}
	a.loadChatLocked(id)
	server := httptest.NewServer(a.handler())
	defer server.Close()
	post := func(id, name string, want int) {
		t.Helper()
		response := postLocal(t, server, a, "/api/chat/rename", map[string]string{"id": id, "title": name})
		defer response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("rename status=%d want %d", response.StatusCode, want)
		}
	}
	post(id, "", 400)
	post(id, strings.Repeat("汉", 81), 400)
	post("missing", "changed", 404)
	a.busy = true
	post(id, "blocked", 409)
	a.busy = false
	post(id, "  Project   一期\n任务  ", 200)
	if chat.Title != "Project 一期 任务" || chat.Updated != updated || a.state.Active != id || len(chat.Events) != 1 || len(a.history) != 1 || a.history[0].Content != "original task" {
		t.Fatal("rename changed task state")
	}
	b := newApp()
	if err := b.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	if b.activeLocked().Title != chat.Title || len(b.history) != 1 {
		t.Fatal("rename not durable")
	}
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	a.storePath = filepath.Join(bad, "state.json")
	post(id, chat.Title, 200) // no-op doesn't write
	post(id, "not saved", 500)
	if chat.Title != "Project 一期 任务" {
		t.Fatal("failed rename not rolled back")
	}
}
