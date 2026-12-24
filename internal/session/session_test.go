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

func TestSummarizePrompt(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "pergunta simples",
			input: "como configurar TLS no Nginx?",
			want:  "Como configurar TLS no Nginx?",
		},
		{
			name:  "saudacao e cortesia",
			input: "Olá! Por favor, implemente autenticação OAuth2 em Go. Depois crie testes.",
			want:  "Implemente autenticação OAuth2 em Go",
		},
		{
			name:  "markdown e link",
			input: "## Refatorar **módulo** `session.go` conforme [RFC](https://example.com/rfc)\n\nDetalhes abaixo.",
			want:  "Refatorar módulo session.go conforme RFC",
		},
		{
			name:  "extensao e versao nao cortam frase",
			input: "Corrigir bug em internal/tui/model.go na versão v1.2 do marshell.",
			want:  "Corrigir bug em internal/tui/model.go na versão v1.2 do…",
		},
		{
			name:  "ignora bloco de codigo quando ha texto",
			input: "Analise o erro abaixo no parser:\n```go\nfunc broken() {}\n```",
			want:  "Analise o erro abaixo no parser",
		},
		{
			name:  "fallback para bloco de codigo",
			input: "```go\nfunc main() {\n\tfmt.Println(\"ok\")\n}\n```",
			want:  "Func main() {",
		},
		{
			name:  "dispatch com heading",
			input: "[dispatch -> agy-code | spec: ~/pesquisa/plano-api.md]\n\nExecute o plano/spec descrito em `/tmp/plano-api.md` no diretório `/tmp/work`.\n\n---\n\n# Plano API REST\nCriar endpoint /health",
			want:  "Dispatch: Plano API REST",
		},
		{
			name:  "dispatch sem conteudo cai para nome do arquivo",
			input: "[dispatch -> agy-code | spec: ~/pesquisa/plano-api.md]\n\nExecute o plano/spec descrito em `/tmp/plano-api.md`.\n\n---\n",
			want:  "Dispatch: plano-api.md",
		},
		{
			name:  "vazio",
			input: "   \n\t  ",
			want:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SummarizePrompt(tc.input)
			if got != tc.want {
				t.Fatalf("SummarizePrompt(%q)\n got: %q\nwant: %q", tc.input, got, tc.want)
			}
			if len([]rune(got)) > DefaultMaxTitleRunes {
				t.Fatalf("title exceeded max runes (%d): %q", DefaultMaxTitleRunes, got)
			}
		})
	}
}

func TestSessionAutoTitleFromInitialPromptAndLegacyLoad(t *testing.T) {
	tmp := t.TempDir()
	mgr, err := NewManager(filepath.Join(tmp, "sessions"))
	if err != nil {
		t.Fatalf("NewManager error: %v", err)
	}

	// 1. Sessão sem nome inicia sem título e gera resumo a partir do primeiro prompt do usuário.
	s, err := mgr.New("/tmp/research", "/tmp/work", "research")
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	if s.Meta.HasTitle() || s.Meta.DisplayTitle() != s.Meta.ID {
		t.Fatalf("expected untitled session initially, got meta=%+v", s.Meta)
	}

	// Mensagem de sistema não define título.
	if err := mgr.AppendMessage(s, Message{Role: RoleSystem, Agent: "research", Content: "aviso interno"}); err != nil {
		t.Fatalf("AppendMessage system error: %v", err)
	}
	if s.Meta.HasTitle() {
		t.Fatalf("system message must not set title, got %q", s.Meta.Title)
	}

	// Primeiro prompt do usuário gera e persiste o título.
	if err := mgr.AppendMessage(s, Message{
		Role:    RoleUser,
		Agent:   "research",
		Dir:     "/tmp/research",
		Content: "Olá, implemente os títulos das sessões com resumo do prompt inicial.",
	}); err != nil {
		t.Fatalf("AppendMessage user 1 error: %v", err)
	}
	firstTitle := s.Meta.Title
	if firstTitle == "" || !strings.Contains(firstTitle, "títulos das sessões") {
		t.Fatalf("unexpected generated title: %q", firstTitle)
	}

	// Segundo prompt do usuário não sobrescreve o título inicial.
	if err := mgr.AppendMessage(s, Message{
		Role:    RoleUser,
		Agent:   "research",
		Dir:     "/tmp/research",
		Content: "Outro assunto completamente diferente",
	}); err != nil {
		t.Fatalf("AppendMessage user 2 error: %v", err)
	}
	if s.Meta.Title != firstTitle {
		t.Fatalf("subsequent prompt overwrote title: got %q want %q", s.Meta.Title, firstTitle)
	}

	loaded, err := mgr.Load(s.Meta.ID)
	if err != nil {
		t.Fatalf("Load error: %v", err)
	}
	if loaded.Meta.Title != firstTitle {
		t.Fatalf("persisted title mismatch: got %q want %q", loaded.Meta.Title, firstTitle)
	}

	// SetTitle atualiza manualmente e persiste.
	if err := mgr.SetTitle(s, "  Título   Customizado\nManual "); err != nil {
		t.Fatalf("SetTitle error: %v", err)
	}
	reloaded, err := mgr.Load(s.Meta.ID)
	if err != nil {
		t.Fatalf("reload error: %v", err)
	}
	if reloaded.Meta.Title != "Título Customizado Manual" {
		t.Fatalf("expected custom title persisted, got %q", reloaded.Meta.Title)
	}

	// RotateSession em sessão sem Name limpa o título automático para o próximo ciclo.
	_, rotated, err := mgr.RotateSession(reloaded)
	if err != nil {
		t.Fatalf("RotateSession error: %v", err)
	}
	if rotated.Meta.HasTitle() {
		t.Fatalf("expected rotated unnamed session to start untitled, got %q", rotated.Meta.Title)
	}

	// 2. Sessão nomeada explicitamente preserva o nome como título mesmo após prompt.
	named, err := mgr.NewNamed("sprint-auth", "/tmp/research", "/tmp/work", "research")
	if err != nil {
		t.Fatalf("NewNamed error: %v", err)
	}
	if named.Meta.Title != "sprint-auth" {
		t.Fatalf("expected named session title sprint-auth, got %q", named.Meta.Title)
	}
	if err := mgr.AppendMessage(named, Message{Role: RoleUser, Agent: "research", Content: "prompt qualquer"}); err != nil {
		t.Fatalf("AppendMessage named error: %v", err)
	}
	if named.Meta.Title != "sprint-auth" {
		t.Fatalf("expected explicit session name preserved, got %q", named.Meta.Title)
	}

	// 3. Compatibilidade retroativa: JSONL legado sem campo "title" deriva título do 1º prompt.
	legacyID := "20261224-100000-legacy"
	legacyJSONL := `{"type":"meta","meta":{"id":"20261224-100000-legacy","created_at":"2026-12-24T10:00:00Z","updated_at":"2026-12-24T10:00:00Z","research_dir":"/tmp/r","work_dir":"/tmp/w","active_agent":"research"}}` + "\n" +
		`{"type":"message","message":{"id":"m1","timestamp":"2026-12-24T10:00:05Z","role":"user","agent":"research","content":"Investigar vazamento de memória no worker"}}` + "\n"
	if err := os.WriteFile(filepath.Join(mgr.SessionsDir(), legacyID+".jsonl"), []byte(legacyJSONL), 0o644); err != nil {
		t.Fatalf("write legacy jsonl: %v", err)
	}
	legacy, err := mgr.Load(legacyID)
	if err != nil {
		t.Fatalf("Load legacy error: %v", err)
	}
	if legacy.Meta.Title != "Investigar vazamento de memória no worker" {
		t.Fatalf("expected derived legacy title, got %q", legacy.Meta.Title)
	}
}
