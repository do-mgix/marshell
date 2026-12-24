package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSessionManagerLifecycle(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}

	s1, err := mgr.New("/tmp/research", "/tmp/projectA", "research")
	if err != nil {
		t.Fatalf("New s1 error: %v", err)
	}
	if err := mgr.AppendMessage(s1, Message{Sender: SenderUser, Agent: "research", Content: "olá"}); err != nil {
		t.Fatalf("AppendMessage user error: %v", err)
	}
	if err := mgr.AppendMessage(s1, Message{Sender: SenderAgent, Agent: "research", Content: "# Plano\n1. Passo"}); err != nil {
		t.Fatalf("AppendMessage agent error: %v", err)
	}

	s1.Meta.WorkDir = "/tmp/projectB"
	s1.Meta.ActiveAgent = "claude"
	if err := mgr.SaveMeta(s1); err != nil {
		t.Fatalf("SaveMeta error: %v", err)
	}

	loaded, err := mgr.Load(s1.Meta.ID)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if loaded.Meta.WorkDir != "/tmp/projectB" || loaded.Meta.ActiveAgent != "claude" {
		t.Fatalf("unexpected loaded meta: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(loaded.Messages))
	}
	if loaded.Messages[0].Content != "olá" || loaded.Messages[1].Sender != SenderAgent {
		t.Fatalf("unexpected messages: %+v", loaded.Messages)
	}

	time.Sleep(10 * time.Millisecond)
	s2, err := mgr.New("/tmp/research", "/tmp/projectC", "gemini")
	if err != nil {
		t.Fatalf("New s2 error: %v", err)
	}

	list, err := mgr.List()
	if err != nil {
		t.Fatalf("List error: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 sessions, got %d", len(list))
	}
	if list[0].ID != s2.Meta.ID {
		t.Fatalf("expected newest session %s first, got %s", s2.Meta.ID, list[0].ID)
	}
}

func TestResetContextArchivesAndClears(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}
	s, err := mgr.New("/tmp/research", "/tmp/project", "claude")
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	ctxFile := filepath.Join(tmp, "contexts", "claude.md")
	if err := os.MkdirAll(filepath.Dir(ctxFile), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(ctxFile, []byte("contexto antigo importante"), 0o644); err != nil {
		t.Fatalf("write context: %v", err)
	}

	archived, target, err := mgr.ResetContext(s, "claude", ctxFile)
	if err != nil {
		t.Fatalf("ResetContext error: %v", err)
	}
	if target != ctxFile {
		t.Fatalf("expected target=%s, got %s", ctxFile, target)
	}
	if archived == "" {
		t.Fatal("expected archived path, got empty")
	}
	archivedBytes, err := os.ReadFile(archived)
	if err != nil || string(archivedBytes) != "contexto antigo importante" {
		t.Fatalf("unexpected archived content: %q (err=%v)", string(archivedBytes), err)
	}
	clearedBytes, err := os.ReadFile(ctxFile)
	if err != nil || len(clearedBytes) != 0 {
		t.Fatalf("expected cleared context file, got %d bytes (err=%v)", len(clearedBytes), err)
	}
}

func TestDirHistoryAndCandidates(t *testing.T) {
	tmp := t.TempDir()
	fav := filepath.Join(tmp, "fav")
	sub := filepath.Join(tmp, "cur", "sub1")
	_ = os.MkdirAll(fav, 0o755)
	_ = os.MkdirAll(sub, 0o755)
	_ = os.MkdirAll(filepath.Join(tmp, "cur", ".hidden"), 0o755)

	histPath := filepath.Join(tmp, "dir_history.json")
	h := NewDirHistory(histPath)
	if err := h.Record(fav); err != nil {
		t.Fatalf("Record fav error: %v", err)
	}
	if err := h.Record(filepath.Join(tmp, "cur")); err != nil {
		t.Fatalf("Record cur error: %v", err)
	}

	hReload := NewDirHistory(histPath)
	list := hReload.List()
	if len(list) != 2 || list[0] != filepath.Join(tmp, "cur") {
		t.Fatalf("unexpected persisted history: %+v", list)
	}

	cands := CollectDirectoryCandidates([]string{fav}, list, filepath.Join(tmp, "cur"))
	foundFav, foundSub := false, false
	for _, c := range cands {
		if c.Path == fav && c.Tag == "fav" {
			foundFav = true
		}
		if c.Path == sub && c.Tag == "sub" {
			foundSub = true
		}
		if filepath.Base(c.Path) == ".hidden" {
			t.Fatal("hidden dir should not be listed as sub candidate")
		}
	}
	if !foundFav || !foundSub {
		t.Fatalf("missing expected candidates in %+v", cands)
	}
}
