package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionManagerLifecycle(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}

	s1, err := mgr.NewNamed("arquitetura v1", "/tmp/research", "/tmp/projectA", "research")
	if err != nil {
		t.Fatalf("NewNamed s1 error: %v", err)
	}
	if !strings.HasPrefix(s1.Meta.ID, "arquitetura-v1-") || s1.Meta.Name != "arquitetura v1" {
		t.Fatalf("unexpected named session meta: %+v", s1.Meta)
	}
	if err := mgr.AppendMessage(s1, Message{Role: RoleUser, Agent: "research", Dir: "/tmp/research", Content: "olá"}); err != nil {
		t.Fatalf("AppendMessage user error: %v", err)
	}
	if err := mgr.AppendMessage(s1, Message{Role: RoleAgent, Agent: "research", Dir: "/tmp/research", Content: "# Plano\n1. Passo"}); err != nil {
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
	if loaded.Meta.WorkDir != "/tmp/projectB" || loaded.Meta.ActiveAgent != "claude" || loaded.Meta.Name != "arquitetura v1" {
		t.Fatalf("unexpected loaded meta: %+v", loaded.Meta)
	}
	if len(loaded.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(loaded.Messages))
	}
	if loaded.Messages[0].Content != "olá" || loaded.Messages[0].Dir != "/tmp/research" || loaded.Messages[1].EffectiveRole() != RoleAgent {
		t.Fatalf("unexpected messages: %+v", loaded.Messages)
	}

	time.Sleep(10 * time.Millisecond)
	s2, err := mgr.New("/tmp/research", "/tmp/projectC", "agy-code")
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

func TestResetContextFileDirectoryAndSafety(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}
	s, err := mgr.New("/tmp/research", "/tmp/project", "claude")
	if err != nil {
		t.Fatalf("New error: %v", err)
	}

	// Arquivo irmão fora do context_path que JAMAIS pode ser tocado.
	siblingKeep := filepath.Join(tmp, "contexts", "untouched.md")
	_ = os.MkdirAll(filepath.Dir(siblingKeep), 0o755)
	_ = os.WriteFile(siblingKeep, []byte("preservar"), 0o644)

	// 1. Reset de arquivo context_path.
	ctxFile := filepath.Join(tmp, "contexts", "claude.md")
	if err := os.WriteFile(ctxFile, []byte("contexto antigo importante"), 0o644); err != nil {
		t.Fatalf("write context: %v", err)
	}

	archived, target, err := mgr.ResetContext(s, "claude", ctxFile)
	if err != nil {
		t.Fatalf("ResetContext file error: %v", err)
	}
	if target != ctxFile || archived == "" {
		t.Fatalf("unexpected reset file result: archived=%q target=%q", archived, target)
	}
	archivedBytes, err := os.ReadFile(archived)
	if err != nil || string(archivedBytes) != "contexto antigo importante" {
		t.Fatalf("unexpected archived content: %q (err=%v)", string(archivedBytes), err)
	}
	clearedBytes, err := os.ReadFile(ctxFile)
	if err != nil || len(clearedBytes) != 0 {
		t.Fatalf("expected cleared context file, got %d bytes (err=%v)", len(clearedBytes), err)
	}

	// 2. Reset de diretório context_path.
	ctxDir := filepath.Join(tmp, "contexts", "agy-dir")
	_ = os.MkdirAll(filepath.Join(ctxDir, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(ctxDir, "nested", "state.txt"), []byte("estado-dir"), 0o644)

	archivedDir, targetDir, err := mgr.ResetContext(s, "agy", ctxDir)
	if err != nil {
		t.Fatalf("ResetContext dir error: %v", err)
	}
	if targetDir != ctxDir || archivedDir == "" {
		t.Fatalf("unexpected reset dir result: archived=%q target=%q", archivedDir, targetDir)
	}
	archivedNested, err := os.ReadFile(filepath.Join(archivedDir, "nested", "state.txt"))
	if err != nil || string(archivedNested) != "estado-dir" {
		t.Fatalf("expected archived dir file, got %q (err=%v)", string(archivedNested), err)
	}
	rem, err := os.ReadDir(ctxDir)
	if err != nil || len(rem) != 0 {
		t.Fatalf("expected empty context dir after reset, got %d items (err=%v)", len(rem), err)
	}

	// Confirma que arquivo irmão fora do context_path não foi alterado.
	keepBytes, err := os.ReadFile(siblingKeep)
	if err != nil || string(keepBytes) != "preservar" {
		t.Fatalf("sibling file outside context_path was affected: %q (err=%v)", string(keepBytes), err)
	}

	// 3. Segurança: recusa caminhos perigosos (/, $HOME e ~/.gemini).
	if _, _, err := mgr.ResetContext(s, "claude", "/"); err == nil {
		t.Fatal("expected error refusing root path /")
	}
	if home, err := os.UserHomeDir(); err == nil {
		if _, _, err := mgr.ResetContext(s, "claude", home); err == nil {
			t.Fatal("expected error refusing HOME directory")
		}
		if _, _, err := mgr.ResetContext(s, "research", filepath.Join(home, ".gemini")); err == nil {
			t.Fatal("expected error refusing ~/.gemini global directory")
		}
	}
}

func TestRotateSessionArchivesPreviousAndGeneratesNewID(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}

	s1, err := mgr.NewNamed("pesquisa-auth", "/tmp/research", "/tmp/proj", "research")
	if err != nil {
		t.Fatalf("NewNamed error: %v", err)
	}
	if err := mgr.AppendMessage(s1, Message{Role: RoleUser, Agent: "research", Dir: "/tmp/research", Content: "pergunta 1"}); err != nil {
		t.Fatalf("AppendMessage error: %v", err)
	}

	archived, s2, err := mgr.RotateSession(s1)
	if err != nil {
		t.Fatalf("RotateSession error: %v", err)
	}
	if archived == "" {
		t.Fatal("expected archived JSONL path, got empty")
	}
	if _, err := os.Stat(archived); err != nil {
		t.Fatalf("archived JSONL missing at %s: %v", archived, err)
	}
	if s2.Meta.ID == s1.Meta.ID {
		t.Fatalf("expected rotated session ID to differ from %s", s1.Meta.ID)
	}
	if s2.Meta.ResearchDir != "/tmp/research" || s2.Meta.WorkDir != "/tmp/proj" || s2.Meta.ActiveAgent != "research" || s2.Meta.Name != "pesquisa-auth" {
		t.Fatalf("expected metadata preserved on rotation, got %+v", s2.Meta)
	}
	if len(s2.Messages) != 0 {
		t.Fatalf("expected fresh empty messages after rotation, got %d", len(s2.Messages))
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
