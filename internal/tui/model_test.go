package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marshell/internal/agent"
	"marshell/internal/config"
	"marshell/internal/session"
	"marshell/internal/shell"

	tea "github.com/charmbracelet/bubbletea"
)

func newTestAppModel(t *testing.T) (*AppModel, string, string) {
	t.Helper()
	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "research")
	workDir := filepath.Join(tmp, "projectA")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		FavoriteDirs: []string{researchDir, workDir},
		Agents: []config.AgentConfig{
			{
				Name:        "research",
				Role:        config.RoleResearch,
				Type:        "cli",
				Command:     "sh",
				Args:        []string{"-c", `printf "%s" "$1"`, "_", "{{prompt}}"},
				ContextPath: filepath.Join(tmp, "contexts", "research.md"),
			},
			{
				Name:        "claude",
				Role:        config.RoleCode,
				Mode:        config.ModeStream,
				Type:        "cli",
				Command:     "sh",
				Args:        []string{"-c", `printf "%s" "$1"`, "_", "{{prompt}}"},
				ContextPath: filepath.Join(tmp, "contexts", "claude.md"),
			},
			{
				Name:        "agy",
				Role:        config.RoleCode,
				Mode:        config.ModeInteractive,
				Type:        "cli",
				Command:     "sh",
				Args:        []string{"-c", "true"},
				ContextPath: filepath.Join(tmp, "contexts", "agy.md"),
			},
		},
	}

	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(nil)
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 30})
	return m, researchDir, workDir
}

func TestPickerFuzzyFilter(t *testing.T) {
	p := NewPickerModel()
	p.Open("Dirs", []PickerItem{
		{Label: "~/projetos/marshell", Value: "/home/u/projetos/marshell", Tag: "fav"},
		{Label: "~/pesquisa", Value: "/home/u/pesquisa", Tag: "fav"},
		{Label: "~/projetos/api-backend", Value: "/home/u/projetos/api-backend", Tag: "recent"},
	})

	for _, r := range "mrsh" {
		p.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if len(p.Filtered) == 0 || p.Filtered[0].Value != "/home/u/projetos/marshell" {
		t.Fatalf("expected marshell matched first, got %+v", p.Filtered)
	}

	item, ok, cancelled, _ := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !ok || cancelled || item.Value != "/home/u/projetos/marshell" {
		t.Fatalf("unexpected enter result: item=%+v ok=%v cancelled=%v", item, ok, cancelled)
	}
}

func TestWorkDirSuggestionRequiresExplicitConfirmation(t *testing.T) {
	m, _, workDir := newTestAppModel(t)
	otherDir := filepath.Join(filepath.Dir(workDir), "projectB")
	_ = os.MkdirAll(otherDir, 0o755)

	m.agentRunning = true
	m.agentRunID = 1
	m.agentTarget = "research"
	m.agentBuf.WriteString("Sugestão:\nMARSHELL_SUGGEST_DIR: " + otherDir + "\n")

	m.handleAgentChunk(agentChunkMsg{
		runID: 1,
		event: agent.StreamEvent{Type: agent.EventDone},
	})

	if m.mode != ModeConfirmDir {
		t.Fatalf("expected ModeConfirmDir, got %v", m.mode)
	}
	if m.session.Meta.WorkDir != workDir {
		t.Fatalf("work_dir must not change before confirmation, got %s", m.session.Meta.WorkDir)
	}

	view := m.renderBottomBar()
	if !strings.Contains(view, "Mudar work_dir para "+otherDir+"? [y/n]") {
		t.Fatalf("expected confirmation prompt in bottom bar, got %q", view)
	}

	// Recusa com 'n' mantém o diretório atual e não adiciona ao histórico.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.mode != ModeNormal || m.session.Meta.WorkDir != workDir {
		t.Fatalf("expected decline to preserve work_dir, mode=%v dir=%s", m.mode, m.session.Meta.WorkDir)
	}
	for _, h := range m.dirHistory.List() {
		if h == otherDir {
			t.Fatalf("declined dir %s must not be added to dirHistory", otherDir)
		}
	}

	// Nova sugestão aceita com 'y' altera work_dir e atualiza o histórico.
	m.pendingWorkDir = otherDir
	m.mode = ModeConfirmDir
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if m.mode != ModeNormal || m.session.Meta.WorkDir != otherDir {
		t.Fatalf("expected confirm 'y' to update work_dir to %s, got %s", otherDir, m.session.Meta.WorkDir)
	}
	hist := m.dirHistory.List()
	if len(hist) == 0 || hist[0] != otherDir {
		t.Fatalf("expected confirmed dir %s at top of dirHistory, got %+v", otherDir, hist)
	}
}

func TestDispatchDirXToDirYAndPicker(t *testing.T) {
	m, researchDir, workDir := newTestAppModel(t)
	specPath := filepath.Join(researchDir, "plano-api.md")
	if err := os.WriteFile(specPath, []byte("# Plano API\nCriar endpoint /health"), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}

	// Sem arquivo: abre picker fuzzy com os .md de research_dir.
	m.executeCommand(":dispatch claude")
	if m.overlay != OverlayDispatchPicker {
		t.Fatalf("expected OverlayDispatchPicker, got %v", m.overlay)
	}
	if len(m.picker.All) != 1 || m.picker.All[0].Value != specPath {
		t.Fatalf("expected spec %s in picker, got %+v", specPath, m.picker.All)
	}
	m.picker.Close()
	m.overlay = OverlayNone

	// Com arquivo relativo ao Dir X: executa claude no Dir Y e registra rastreabilidade.
	_, cmd := m.executeCommand(":dispatch claude plano-api.md")
	if cmd == nil {
		t.Fatalf("expected non-nil cmd on dispatch, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()

	if m.agentRunDir != workDir {
		t.Fatalf("expected dispatch to run in workDir %s, got %s", workDir, m.agentRunDir)
	}
	if len(m.session.Messages) == 0 {
		t.Fatal("expected dispatch recorded in session messages")
	}
	last := m.session.Messages[len(m.session.Messages)-1]
	if last.Dir != workDir || !strings.Contains(last.Content, "plano-api.md") {
		t.Fatalf("expected dispatch trace with workDir and spec path, got %+v", last)
	}
}

func TestResetCommandLocallyWithoutLLM(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	ctxPath := m.cfg.Agents[0].ContextPath
	_ = os.MkdirAll(filepath.Dir(ctxPath), 0o755)
	_ = os.WriteFile(ctxPath, []byte("notas antigas"), 0o644)

	m.executeCommand(":reset")
	if m.errMsg != "" {
		t.Fatalf("unexpected error on :reset: %s", m.errMsg)
	}
	data, err := os.ReadFile(ctxPath)
	if err != nil || len(data) != 0 {
		t.Fatalf("expected context file cleared, got %d bytes (err=%v)", len(data), err)
	}
}

func TestResetWithAgyRotatesSessionAndArchivesJSONL(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	m.executeCommand(":agent agy")
	oldID := m.session.Meta.ID

	m.executeCommand(":reset")
	if m.errMsg != "" {
		t.Fatalf("unexpected error on :reset with agy: %s", m.errMsg)
	}
	if m.session.Meta.ID == oldID {
		t.Fatalf("expected new rotated session ID, still got %s", oldID)
	}
	archived := filepath.Join(m.cfg.SessionsDir, "archive", oldID+".jsonl")
	if _, err := os.Stat(archived); err != nil {
		t.Fatalf("expected archived JSONL at %s: %v", archived, err)
	}
}

func TestSearchLinesStripsANSI(t *testing.T) {
	content := "linha 0\n\x1b[32mResultado\x1b[0m importante\nlinha 2\nresultado final"
	matches := FindMatchingLines(content, "resultado")
	if len(matches) != 2 || matches[0] != 1 || matches[1] != 3 {
		t.Fatalf("unexpected matches: %+v", matches)
	}
}

func TestInteractiveAgentExecProcessAndRecord(t *testing.T) {
	m, _, workDir := newTestAppModel(t)
	m.executeCommand(":agent agy")
	if m.activeAgentName() != "agy" {
		t.Fatalf("expected active agent agy, got %s", m.activeAgentName())
	}

	_, cmd := m.startAgentPrompt("agy", "refatore X", "")
	if cmd == nil {
		t.Fatal("expected tea.ExecProcess cmd for interactive agent, got nil")
	}

	m.handleInteractiveDone(interactiveDoneMsg{
		agentName: "agy",
		dir:       workDir,
		err:       nil,
	})
	if len(m.session.Messages) < 2 {
		t.Fatalf("expected user + interactive return messages, got %d", len(m.session.Messages))
	}
	last := m.session.Messages[len(m.session.Messages)-1]
	if !strings.Contains(last.Content, "Sessão interativa") || last.Agent != "agy" {
		t.Fatalf("unexpected interactive return message: %+v", last)
	}
}

func TestSmartAutoScrollPausesWhenScrolledUp(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 15})
	chatTab := m.ensureChatTab()

	var big strings.Builder
	for i := 0; i < 60; i++ {
		big.WriteString("linha de conteúdo para paginação\n")
	}
	m.renderedHistory = big.String()
	m.historyWidth = 98
	m.agentRunning = true
	m.agentRunID = 2
	m.agentTarget = "claude"
	chatTab.AutoScroll = true

	m.updateStreamingViewport()
	if !chatTab.Viewport.AtBottom() {
		t.Fatal("expected viewport at bottom initially")
	}

	// Usuário rola para cima: auto-scroll deve pausar.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if chatTab.AutoScroll {
		t.Fatal("expected autoScroll paused after scrolling up")
	}
	savedOffset := chatTab.Viewport.YOffset

	// Novo chunk chega enquanto usuário lê página anterior.
	m.agentBuf.WriteString("novo bloco\nmais uma linha\n")
	m.updateStreamingViewport()
	if chatTab.Viewport.YOffset != savedOffset {
		t.Fatalf("expected YOffset preserved at %d while paused, got %d", savedOffset, chatTab.Viewport.YOffset)
	}

	// Usuário volta ao fim com G: auto-scroll retoma.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	if !chatTab.AutoScroll || !chatTab.Viewport.AtBottom() {
		t.Fatal("expected autoScroll resumed after pressing G")
	}
}

func TestAgentCommandSwitchAndPicker(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	m.executeCommand(":agent claude")
	if m.activeAgentName() != "claude" {
		t.Fatalf("expected active agent claude, got %s", m.activeAgentName())
	}
	m.executeCommand(":agent")
	if m.overlay != OverlayAgentPicker {
		t.Fatalf("expected OverlayAgentPicker, got %v", m.overlay)
	}
}

func TestStatusLineFormatConsistent(t *testing.T) {
	m, researchDir, workDir := newTestAppModel(t)
	sl := m.renderStatusLine()
	for _, want := range []string{"[NORMAL - CMD]", "research (research)", shortenHome(workDir), "Página "} {
		if !strings.Contains(sl, want) {
			t.Fatalf("expected %q in statusline %q", want, sl)
		}
	}
	if strings.Contains(sl, researchDir) || strings.Contains(sl, "Y:") {
		t.Fatalf("statusline should show only the real work_dir path, got %q", sl)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}, Alt: true})
	m.executeCommand(":agent claude")
	m.mode = ModeInsert
	sl2 := m.renderStatusLine()
	for _, want := range []string{"[INSERT - AGENT]", "claude (code)", shortenHome(workDir), "Página "} {
		if !strings.Contains(sl2, want) {
			t.Fatalf("expected %q in statusline %q", want, sl2)
		}
	}
}

func TestSessionTitleAutoGeneratedInUIAndPicker(t *testing.T) {
	m, researchDir, _ := newTestAppModel(t)

	// Envia prompt inicial e valida geração automática do título.
	_, cmd := m.startAgentPrompt("research", "Olá! Implemente cache Redis para consultas de produtos.", "")
	if cmd == nil {
		t.Fatalf("expected non-nil cmd, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()

	wantTitle := "Implemente cache Redis para consultas de produtos"
	if m.session.Meta.Title != wantTitle {
		t.Fatalf("expected auto session title %q, got %q", wantTitle, m.session.Meta.Title)
	}

	// Título aparece no cabeçalho da conversa e na statusline.
	md := m.buildConversationMarkdown()
	if !strings.HasPrefix(md, "# "+wantTitle+"\n\n") {
		t.Fatalf("expected session title heading in conversation markdown, got %q", md)
	}
	sl := m.renderStatusLine()
	if !strings.Contains(sl, "Implemente cache Redis") {
		t.Fatalf("expected session title in statusline, got %q", sl)
	}

	// Título aparece como Label no picker :session (também via Ctrl+s) e permite busca fuzzy pelo título.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if m.overlay != OverlaySessionPicker {
		t.Fatalf("expected OverlaySessionPicker on Ctrl+s, got %v", m.overlay)
	}
	if len(m.picker.All) == 0 || m.picker.All[0].Label != wantTitle || m.picker.All[0].Value != m.session.Meta.ID {
		t.Fatalf("unexpected session picker item: %+v", m.picker.All)
	}
	for _, r := range "redis" {
		m.picker.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if len(m.picker.Filtered) != 1 || m.picker.Filtered[0].Value != m.session.Meta.ID {
		t.Fatalf("expected fuzzy search by title to match session, got %+v", m.picker.Filtered)
	}
	m.picker.Close()
	m.overlay = OverlayNone

	// :session title renomeia manualmente o título da sessão ativa.
	m.executeCommand(":session title Arquitetura de Cache")
	if m.errMsg != "" {
		t.Fatalf("unexpected error on :session title: %s", m.errMsg)
	}
	if m.session.Meta.Title != "Arquitetura de Cache" {
		t.Fatalf("expected renamed title, got %q", m.session.Meta.Title)
	}

	// Nova sessão iniciada via :dispatch recebe título resumido do spec.
	m.Cleanup()
	m.executeCommand(":session new")
	specPath := filepath.Join(researchDir, "spec-fila.md")
	if err := os.WriteFile(specPath, []byte("# Fila de Eventos\nDetalhes"), 0o644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	_, cmd2 := m.executeCommand(":dispatch claude spec-fila.md")
	if cmd2 == nil {
		t.Fatalf("expected non-nil cmd on dispatch, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()
	if m.session.Meta.Title != "Dispatch: Fila de Eventos" {
		t.Fatalf("expected dispatch title %q, got %q", "Dispatch: Fila de Eventos", m.session.Meta.Title)
	}
}

func TestCtrlPRealChdirShellAndCwdFile(t *testing.T) {
	m, _, workDir := newTestAppModel(t)
	targetDir := filepath.Join(filepath.Dir(workDir), "projectTarget")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir targetDir: %v", err)
	}
	m.cfg.FavoriteDirs = append(m.cfg.FavoriteDirs, targetDir)

	cwdFile := filepath.Join(t.TempDir(), "marshell-cwd")
	m.SetCwdFile(cwdFile)

	// Abre picker via Ctrl+p, filtra pelo diretório alvo e confirma com Enter.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.overlay != OverlayDirPicker {
		t.Fatalf("expected OverlayDirPicker on Ctrl+p, got %v", m.overlay)
	}
	for _, r := range "projectTarget" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.session.Meta.WorkDir != targetDir {
		t.Fatalf("expected work_dir %s, got %s", targetDir, m.session.Meta.WorkDir)
	}

	// Verifica os.Chdir real no processo.
	gotWD, err := os.Getwd()
	if err != nil {
		t.Fatalf("os.Getwd error: %v", err)
	}
	if evalTarget, err := filepath.EvalSymlinks(targetDir); err == nil {
		if evalGot, err2 := filepath.EvalSymlinks(gotWD); err2 == nil && evalGot != evalTarget {
			t.Fatalf("expected process cwd %s, got %s", evalTarget, evalGot)
		}
	}

	// Verifica gravação no arquivo de integração de shell (-cwd-file).
	cwdBytes, err := os.ReadFile(cwdFile)
	if err != nil {
		t.Fatalf("read cwdFile error: %v", err)
	}
	if strings.TrimSpace(string(cwdBytes)) != targetDir {
		t.Fatalf("expected cwdFile %q, got %q", targetDir, strings.TrimSpace(string(cwdBytes)))
	}

	// Verifica que statusline mostra apenas o caminho real (work_dir) mesmo com agente research ativo.
	sl := m.renderStatusLine()
	if !strings.Contains(sl, "projectTarget") || strings.Contains(sl, "Y:") {
		t.Fatalf("expected only real work_dir reflected in statusline, got %q", sl)
	}

	// Verifica que :! pwd executa no work_dir escolhido (mesmo com research ativo).
	_, cmd := m.executeCommand(":! pwd")
	if cmd == nil {
		t.Fatalf("expected shell cmd, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()
	if m.currentTab().Kind != TabShell || m.currentTab().ShellDir != targetDir {
		t.Fatalf("expected :! TabShell in %s, got kind=%v dir=%s", targetDir, m.currentTab().Kind, m.currentTab().ShellDir)
	}

	// Mesmo estando na TabShell, um novo Ctrl+p deve atualizar a etiqueta inferior imediatamente.
	secondDir := filepath.Join(filepath.Dir(workDir), "projectSecond")
	if err := os.MkdirAll(secondDir, 0o755); err != nil {
		t.Fatalf("mkdir secondDir: %v", err)
	}
	m.cfg.FavoriteDirs = append(m.cfg.FavoriteDirs, secondDir)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	for _, r := range "projectSecond" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	slAfter := m.renderStatusLine()
	if !strings.Contains(slAfter, "projectSecond") {
		t.Fatalf("expected statusline badge updated immediately after Ctrl+p on TabShell, got %q", slAfter)
	}
}

func TestPromptBoxHiddenUntilFirstInputAndSingleGreaterPrompt(t *testing.T) {
	m, _, _ := newTestAppModel(t)

	// Antes do primeiro input: input box escondida e viewport aproveita espaço extra (height - 2).
	if m.showPromptBox() {
		t.Fatal("expected prompt box hidden before first input")
	}
	if m.currentTab().Viewport.Height != 28 {
		t.Fatalf("expected viewport height 28 without prompt box, got %d", m.currentTab().Viewport.Height)
	}
	initialView := m.View()
	if strings.Contains(initialView, "Digite um comando shell...") || strings.Contains(initialView, "Digite um prompt") {
		t.Fatalf("prompt box should not be rendered before first input:\n%s", initialView)
	}
	if !strings.Contains(initialView, "[NORMAL - CMD]") {
		t.Fatalf("expected statusline badges visible below viewport:\n%s", initialView)
	}

	// Ao pressionar 'i', input box aparece com apenas um "> ".
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !m.showPromptBox() || m.mode != ModeInsert {
		t.Fatalf("expected prompt box visible in ModeInsert, mode=%v", m.mode)
	}
	if m.currentTab().Viewport.Height != 23 {
		t.Fatalf("expected viewport height 23 with prompt box visible, got %d", m.currentTab().Viewport.Height)
	}
	promptRendered := m.promptIn.View()
	if strings.Contains(promptRendered, "❯") {
		t.Fatalf("did not expect old prompt glyph ❯ in %q", promptRendered)
	}
	if got := strings.Count(promptRendered, "> "); got != 1 {
		t.Fatalf("expected exactly one '> ' prompt in input box, got %d:\n%s", got, promptRendered)
	}

	// Esc volta para NORMAL e esconde a input box novamente (mesmo após digitar ou enviar).
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.showPromptBox() {
		t.Fatal("expected prompt box hidden in NORMAL mode after Esc")
	}

	// Após enviar um input e retornar para NORMAL, a input box continua escondida.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	for _, r := range "echo ok" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected shell cmd on submit in INSERT - CMD, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()
	if m.showPromptBox() || m.mode != ModeNormal {
		t.Fatalf("expected prompt box hidden again in NORMAL mode after submit, show=%v mode=%v", m.showPromptBox(), m.mode)
	}
}

func TestShellCommandSharesTerminalHistory(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	histFile := filepath.Join(t.TempDir(), ".bash_history")
	seed := "git status\ngo test ./...\ngit diff --stat\n"
	if err := os.WriteFile(histFile, []byte(seed), 0o600); err != nil {
		t.Fatalf("seed history: %v", err)
	}
	m.SetShellHistoryPath(histFile)

	// Entra em COMMAND via '/', digita "!" e navega com Up/Down pelo histórico do terminal.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'!'}})

	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.cmdIn.Value(); got != "! git diff --stat" {
		t.Fatalf("1st Up expected '! git diff --stat', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.cmdIn.Value(); got != "! go test ./..." {
		t.Fatalf("2nd Up expected '! go test ./...', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := m.cmdIn.Value(); got != "! git diff --stat" {
		t.Fatalf("Down expected '! git diff --stat', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if got := m.cmdIn.Value(); got != "!" {
		t.Fatalf("Down to draft expected '!', got %q", got)
	}

	// Busca por prefixo "!git" deve filtrar apenas comandos iniciados por "git".
	for _, r := range "git" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.cmdIn.Value(); got != "! git diff --stat" {
		t.Fatalf("prefix Up 1 expected '! git diff --stat', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.cmdIn.Value(); got != "! git status" {
		t.Fatalf("prefix Up 2 expected '! git status', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Executar :! grava o comando no mesmo arquivo de histórico do terminal.
	_, cmd := m.executeCommand(":! echo from-marshell")
	if cmd == nil {
		t.Fatalf("expected shell cmd, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()

	data, err := os.ReadFile(histFile)
	if err != nil {
		t.Fatalf("read histFile: %v", err)
	}
	if !strings.Contains(string(data), "echo from-marshell\n") {
		t.Fatalf("expected executed :! command persisted in terminal history, got:\n%s", string(data))
	}
}

func TestNoDefaultHelpAndPersistentCommandSubPages(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	defer m.Cleanup()

	// 1. Sem help por padrão na inicialização.
	initView := m.View()
	if strings.Contains(initView, "Comandos determinísticos") || strings.Contains(initView, "Atalhos (NORMAL)") {
		t.Fatalf("help must not be displayed by default:\n%s", initView)
	}
	if !strings.Contains(m.renderStatusLine(), "1/1 - [vazio]") {
		t.Fatalf("expected initial sub-page badge '1/1 - [vazio]', got %q", m.renderStatusLine())
	}

	// 2. Executar :! transforma a tela ativa na sub-página do comando (1/1 - [cmd]).
	_, cmd1 := m.executeCommand(":! echo ok-tab-1")
	if cmd1 == nil {
		t.Fatalf("expected cmd1, errMsg=%q", m.errMsg)
	}
	tab1 := m.currentTab()
	if tab1.Kind != TabShell || tab1.ShellCmd != "echo ok-tab-1" {
		t.Fatalf("expected active TabShell for echo ok-tab-1, got %+v", tab1)
	}
	if !strings.Contains(m.renderStatusLine(), "1/1 - [") || !strings.Contains(m.renderStatusLine(), "echo ok-tab-1") {
		t.Fatalf("expected '1/1 - [..echo ok-tab-1]' in statusline, got %q", m.renderStatusLine())
	}

	// Voltar/pressionar Esc no modo NORMAL NÃO sai da tela do output nem volta para o help.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.currentTab() != tab1 || m.currentTab().Kind != TabShell {
		t.Fatalf("Esc in NORMAL must keep last command output active, got kind=%v", m.currentTab().Kind)
	}

	// Logs contínuos (como um servidor) vão crescendo páginas automaticamente.
	var logBurst strings.Builder
	for i := 0; i < 80; i++ {
		logBurst.WriteString("DEBUG server request handled\n")
	}
	m.handleShellChunk(shellChunkMsg{
		runID: tab1.ShellRunID,
		chunk: shell.Chunk{Text: logBurst.String()},
	})
	if pi := ViewportPage(tab1.Viewport); pi.Total <= 1 || pi.Current != pi.Total {
		t.Fatalf("expected growing pages with auto-scroll at last page, got %d/%d", pi.Current, pi.Total)
	}

	// 3. Ctrl+t abre nova tela vazia (2/2 - [vazio]) sem encerrar a sub-página 1.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	if len(m.tabs) != 2 || m.activeTab != 1 || m.currentTab().Kind != TabEmpty {
		t.Fatalf("expected Ctrl+t to open empty tab 2/2, len=%d active=%d kind=%v", len(m.tabs), m.activeTab, m.currentTab().Kind)
	}
	if !strings.Contains(m.renderStatusLine(), "2/2 - [vazio]") {
		t.Fatalf("expected '2/2 - [vazio]' in statusline, got %q", m.renderStatusLine())
	}

	// Novo comando na aba vazia 2 ocupa a aba 2 como 2/2 - [pwd].
	_, cmd2 := m.executeCommand(":! pwd")
	if cmd2 == nil {
		t.Fatalf("expected cmd2, errMsg=%q", m.errMsg)
	}
	if len(m.tabs) != 2 || m.activeTab != 1 || m.currentTab().ShellCmd != "pwd" {
		t.Fatalf("expected 2/2 - [pwd], len=%d active=%d cmd=%q", len(m.tabs), m.activeTab, m.currentTab().ShellCmd)
	}

	// 4. Navegação exclusivamente por Alt+1..Alt+9 (sem Ctrl+1..9 nem dígitos soltos).
	type rawCSISeq []byte
	m.Update(rawCSISeq("\x1b[49;5u")) // Ctrl+1 via CSI u não deve navegar
	if m.activeTab != 1 {
		t.Fatalf("expected Ctrl+1 ignored, active=%d", m.activeTab)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}}) // dígito solto não deve navegar
	if m.activeTab != 1 {
		t.Fatalf("expected bare digit '1' ignored, active=%d", m.activeTab)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'1'}, Alt: true}) // Alt+1
	if m.activeTab != 0 || m.currentTab().ShellCmd != "echo ok-tab-1" {
		t.Fatalf("expected Alt+1 to focus tab 1, active=%d cmd=%q", m.activeTab, m.currentTab().ShellCmd)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'2'}, Alt: true}) // Alt+2
	if m.activeTab != 1 || m.currentTab().ShellCmd != "pwd" {
		t.Fatalf("expected Alt+2 to focus tab 2, active=%d cmd=%q", m.activeTab, m.currentTab().ShellCmd)
	}

	// 5. Ctrl+w fecha a sub-página atual; fechar a última deixa tela vazia 1/1 - [vazio].
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if len(m.tabs) != 1 || m.activeTab != 0 || m.currentTab().ShellCmd != "echo ok-tab-1" {
		t.Fatalf("expected Ctrl+w to close tab 2 and return to tab 1, len=%d active=%d cmd=%q", len(m.tabs), m.activeTab, m.currentTab().ShellCmd)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if len(m.tabs) != 1 || m.currentTab().Kind != TabEmpty {
		t.Fatalf("expected closing last tab to leave a clean empty tab, len=%d kind=%v", len(m.tabs), m.currentTab().Kind)
	}

	// 6. :help abre a ajuda explicitamente quando solicitado.
	m.executeCommand(":help")
	if m.currentTab().Kind != TabDoc || !strings.Contains(m.currentTab().RawContent, "marshell") {
		t.Fatalf("expected :help to open help in TabDoc, kind=%v", m.currentTab().Kind)
	}
}

func TestInsertCmdAndAgentCycleWithAltW(t *testing.T) {
	m, _, workDir := newTestAppModel(t)
	defer m.Cleanup()

	histFile := filepath.Join(t.TempDir(), ".bash_history")
	if err := os.WriteFile(histFile, []byte("git status\nls -la\n"), 0o600); err != nil {
		t.Fatalf("seed hist: %v", err)
	}
	m.SetShellHistoryPath(histFile)

	// Começa em NORMAL - CMD.
	if m.mode != ModeNormal || m.inputTarget != TargetCmd {
		t.Fatalf("expected initial NORMAL - CMD, got mode=%v target=%v", m.mode, m.inputTarget)
	}
	if !strings.Contains(m.renderStatusLine(), "[NORMAL - CMD]") {
		t.Fatalf("expected [NORMAL - CMD] in statusline, got %q", m.renderStatusLine())
	}

	// Alt+w em NORMAL cicla para NORMAL - AGENT e volta para NORMAL - CMD (também via CSI u).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}, Alt: true})
	if m.inputTarget != TargetAgent || !strings.Contains(m.renderStatusLine(), "[NORMAL - AGENT]") {
		t.Fatalf("expected NORMAL - AGENT after Alt+w, target=%v sl=%q", m.inputTarget, m.renderStatusLine())
	}
	type rawCSISeq []byte
	m.Update(rawCSISeq("\x1b[119;3u")) // Alt+w via CSI u
	if m.inputTarget != TargetCmd || !strings.Contains(m.renderStatusLine(), "[NORMAL - CMD]") {
		t.Fatalf("expected NORMAL - CMD after CSI u Alt+w, target=%v sl=%q", m.inputTarget, m.renderStatusLine())
	}

	// Entra em INSERT - CMD, navega no histórico do terminal com Up e executa direto.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if m.mode != ModeInsert || !strings.Contains(m.renderStatusLine(), "[INSERT - CMD]") {
		t.Fatalf("expected [INSERT - CMD], mode=%v sl=%q", m.mode, m.renderStatusLine())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := m.promptIn.Value(); got != "ls -la" {
		t.Fatalf("expected terminal history 'ls -la' in INSERT - CMD, got %q", got)
	}
	_, cmdShell := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmdShell == nil {
		t.Fatalf("expected shell execution from INSERT - CMD, errMsg=%q", m.errMsg)
	}
	if m.currentTab().Kind != TabShell || m.currentTab().ShellCmd != "ls -la" {
		t.Fatalf("expected TabShell for 'ls -la', got kind=%v cmd=%q", m.currentTab().Kind, m.currentTab().ShellCmd)
	}

	// Comando `cd` direto em INSERT - CMD altera work_dir e etiqueta inferior.
	subDir := filepath.Join(workDir, "subapp")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("mkdir subapp: %v", err)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	for _, r := range "cd subapp" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.session.Meta.WorkDir != subDir {
		t.Fatalf("expected cd in INSERT - CMD to update work_dir to %s, got %s", subDir, m.session.Meta.WorkDir)
	}
	if !strings.Contains(m.renderStatusLine(), "subapp") {
		t.Fatalf("expected statusline updated with subapp, got %q", m.renderStatusLine())
	}

	// Em INSERT - CMD, Alt+w cicla para INSERT - AGENT sem inserir 'w' e envia prompt ao agente.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'w'}, Alt: true})
	if m.mode != ModeInsert || m.inputTarget != TargetAgent || m.promptIn.Value() != "" {
		t.Fatalf("expected clean INSERT - AGENT after Alt+w, mode=%v target=%v val=%q", m.mode, m.inputTarget, m.promptIn.Value())
	}
	if !strings.Contains(m.renderStatusLine(), "[INSERT - AGENT]") {
		t.Fatalf("expected [INSERT - AGENT] in statusline, got %q", m.renderStatusLine())
	}
	for _, r := range "resuma o projeto" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmdAgent := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmdAgent == nil {
		t.Fatalf("expected agent execution from INSERT - AGENT, errMsg=%q", m.errMsg)
	}
	if m.currentTab().Kind != TabChat || len(m.session.Messages) == 0 {
		t.Fatalf("expected TabChat with recorded prompt, kind=%v msgs=%d", m.currentTab().Kind, len(m.session.Messages))
	}
}

func TestPersistentResearchAgentLivesInBackgroundUntilCtrlWOrCleanup(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	script := `
printf '{"event":"init","conversation_id":"conv-bg-99"}\n'
turn=0
while IFS= read -r line; do
  turn=$((turn + 1))
  printf '{"event":"step_update","step_update":{"conversation_id":"conv-bg-99","state":"ACTIVE","step_type":"agent_response","text_delta":"resp-%d"}}\n' "$turn"
  printf '{"event":"result","result":{"conversation_id":"conv-bg-99","status":"SUCCESS","response":"resp-%d"}}\n' "$turn"
done
`
	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Agents: []config.AgentConfig{
			{
				Name:    "research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", script, "--input-format", "stream-json"},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	defer m.Cleanup()

	drainUntilTurnDone := func(runID int, ch <-chan agent.PersistentEvent) {
		t.Helper()
		for ev := range ch {
			m.handlePersistentAgentEvent(persistentAgentEventMsg{runID: runID, event: ev})
			if ev.Type == agent.PersistentEventTurnDone {
				return
			}
		}
		t.Fatal("channel closed before PersistentEventTurnDone")
	}

	// 1. Envia primeiro prompt de pesquisa: inicia processo persistente em segundo plano.
	_, cmd1 := m.startAgentPrompt("research", "primeira duvida", "")
	if cmd1 == nil {
		t.Fatalf("expected non-nil cmd on turn 1, errMsg=%q", m.errMsg)
	}
	chatTab := m.currentTab()
	if chatTab.Kind != TabChat || chatTab.AgentProc == nil || !chatTab.AgentProc.Alive() {
		t.Fatalf("expected alive persistent AgentProc on chatTab, got %+v", chatTab)
	}
	proc1 := chatTab.AgentProc
	runID1 := chatTab.AgentProcRunID
	drainUntilTurnDone(runID1, proc1.Events())

	// Após responder, o processo continua vivo em segundo plano (indicador ● research).
	if !proc1.Alive() || chatTab.AgentBusy {
		t.Fatalf("expected AgentProc alive and idle after turn 1, alive=%v busy=%v", proc1.Alive(), chatTab.AgentBusy)
	}
	if !strings.Contains(m.renderStatusLine(), "● research") {
		t.Fatalf("expected '● research' indicator in statusline, got %q", m.renderStatusLine())
	}

	// 2. Abre outra aba (Ctrl+t) e roda um comando: pesquisa continua viva em segundo plano na aba 1.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	_, shellCmd := m.executeShellInput("echo paralelo")
	if shellCmd == nil {
		t.Fatalf("expected shell cmd on tab 2, errMsg=%q", m.errMsg)
	}
	if !proc1.Alive() {
		t.Fatal("expected research AgentProc still alive in background while using tab 2")
	}

	// 3. Envia segundo prompt para research: reutiliza o MESMO processo/conversa (sem reiniciar!).
	_, cmd2 := m.startAgentPrompt("research", "segunda duvida na mesma conversa", "")
	if cmd2 == nil {
		t.Fatalf("expected non-nil cmd on turn 2, errMsg=%q", m.errMsg)
	}
	if m.currentTab() != chatTab || chatTab.AgentProc != proc1 || chatTab.AgentProcRunID != runID1 {
		t.Fatal("expected turn 2 to reuse the exact same persistent AgentProc and tab")
	}
	drainUntilTurnDone(runID1, proc1.Events())
	lastMsg := m.session.Messages[len(m.session.Messages)-1]
	if lastMsg.Content != "resp-2" {
		t.Fatalf("expected turn 2 reply 'resp-2' from same process, got %q", lastMsg.Content)
	}
	if !proc1.Alive() {
		t.Fatal("expected AgentProc still alive after turn 2")
	}

	// 4. Fechar a aba de pesquisa com Ctrl+w encerra o processo persistente.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if proc1.Alive() {
		t.Fatal("expected Ctrl+w on research tab to close persistent AgentProc")
	}

	// 5. Novo prompt abre novo processo; Ctrl+c ocioso faz encerramento total (Cleanup + Quit).
	_, cmd3 := m.startAgentPrompt("research", "nova pesquisa", "")
	if cmd3 == nil {
		t.Fatalf("expected non-nil cmd on turn 3, errMsg=%q", m.errMsg)
	}
	proc2 := m.currentTab().AgentProc
	drainUntilTurnDone(m.currentTab().AgentProcRunID, proc2.Events())
	if !proc2.Alive() {
		t.Fatal("expected proc2 alive before Ctrl+c")
	}
	_, quitCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if quitCmd == nil {
		t.Fatal("expected tea.Quit on idle Ctrl+c")
	}
	if proc2.Alive() {
		t.Fatal("expected Ctrl+c total to close persistent AgentProc")
	}
}

func TestSlashCommandsAutocompleteHelpAndCtrlFSearch(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	defer m.Cleanup()

	// ':' funciona como alias de compatibilidade (ex: :vista) abrindo o mesmo ModeCommand com prompt '/'.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{':'}})
	if m.mode != ModeCommand || m.cmdIn.Prompt != "/" {
		t.Fatalf("expected ':' alias to open ModeCommand with '/' prompt, mode=%v prompt=%q", m.mode, m.cmdIn.Prompt)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	if m.mode != ModeCommand || m.cmdIn.Prompt != "/" {
		t.Fatalf("expected ModeCommand with '/' prompt, mode=%v prompt=%q", m.mode, m.cmdIn.Prompt)
	}
	if len(m.cmdCompletions) == 0 {
		t.Fatal("expected initial command completions upon pressing '/'")
	}

	// Digita "ag", aperta Tab -> completa "agent"; digita " c" e Tab -> completa "agent claude".
	for _, r := range "ag" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if got := m.cmdIn.Value(); got != "agent" {
		t.Fatalf("expected Tab to complete 'agent', got %q", got)
	}
	for _, r := range " c" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if got := m.cmdIn.Value(); got != "agent claude" {
		t.Fatalf("expected Tab to complete 'agent claude', got %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.activeAgentName() != "claude" {
		t.Fatalf("expected active agent claude after /agent claude, got %s", m.activeAgentName())
	}

	// '/?' abre ajuda contendo todos os comandos possíveis de '/'.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'/'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	tab := m.currentTab()
	if tab.Kind != TabDoc || tab.Title != "help" {
		t.Fatalf("expected /? to open help TabDoc, got kind=%v title=%q", tab.Kind, tab.Title)
	}
	for _, sp := range AllCommandSpecs() {
		if !strings.Contains(tab.DocRawMD, sp.Usage) {
			t.Fatalf("expected help doc to include command %q", sp.Usage)
		}
	}

	// Ctrl+f abre pesquisa no buffer e encontra ocorrências.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	if m.mode != ModeSearch {
		t.Fatalf("expected Ctrl+f to open ModeSearch, got %v", m.mode)
	}
	for _, r := range "dispatch" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if len(m.searchLines) == 0 {
		t.Fatalf("expected Ctrl+f search to find 'dispatch' in help buffer, errMsg=%q", m.errMsg)
	}
}

func TestCtrlAAgentPickerDiscoversAichatAndAgyModelsAndYolo(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Agents: []config.AgentConfig{
			{
				Name:                 "research",
				Role:                 config.RoleResearch,
				Mode:                 config.ModeStream,
				Type:                 "cli",
				Command:              "agy",
				DangerouslySkipPerms: true,
				Yolo:                 true,
				Args:                 []string{"-p", "{{prompt}}"},
			},
			{
				Name:        "aichat-research",
				Role:        config.RoleResearch,
				Mode:        config.ModeStream,
				Type:        "cli",
				Command:     "aichat",
				Description: "Pesquisa via aichat",
				Args:        []string{"-s", "{{session_id}}", "--save-session", "{{prompt}}"},
			},
			{
				Name:        "aichat-code",
				Role:        config.RoleCode,
				Mode:        config.ModeStream,
				Type:        "cli",
				Command:     "aichat",
				Description: "Código via aichat (não recomendado)",
				Args:        []string{"-s", "{{session_id}}", "--save-session", "{{prompt}}"},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(func(_ context.Context, command string) ([]agent.ModelOption, error) {
		switch command {
		case "agy":
			return []agent.ModelOption{
				{ID: "gemini-4-neon-high", Display: "Gemini Neon (High)"},
			}, nil
		case "aichat":
			return []agent.ModelOption{
				{ID: "gemini:gemini-3.5-flash", Display: "gemini:gemini-3.5-flash"},
				{ID: "gemini:gemini-pro-latest", Display: "gemini:gemini-pro-latest"},
			}, nil
		}
		return nil, nil
	})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	defer m.Cleanup()

	// Statusline exibe indicador [YOLO] quando dangerously_skip_permissions está ativo.
	if !strings.Contains(m.renderStatusLine(), "[YOLO]") {
		t.Fatalf("expected [YOLO] badge in statusline, got %q", m.renderStatusLine())
	}

	// Ctrl+a abre o picker /agent contendo os agentes e todos os modelos descobertos.
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	if m.overlay != OverlayAgentPicker {
		t.Fatalf("expected OverlayAgentPicker on Ctrl+a, got %v", m.overlay)
	}

	foundAgyModel := false
	foundAichatResModel := false
	foundAichatCodeWarn := false
	for _, it := range m.picker.All {
		if it.Label == "research :: gemini-4-neon-high" && strings.Contains(it.Tag, "yolo") {
			foundAgyModel = true
		}
		if it.Label == "aichat-research :: gemini:gemini-3.5-flash" {
			foundAichatResModel = true
		}
		if it.Label == "aichat-code :: gemini:gemini-pro-latest" && strings.Contains(it.Detail, "não recomendado") {
			foundAichatCodeWarn = true
		}
	}
	if !foundAgyModel || !foundAichatResModel || !foundAichatCodeWarn {
		t.Fatalf("missing expected model entries in picker: agy=%v aichatRes=%v aichatCode=%v items=%+v",
			foundAgyModel, foundAichatResModel, foundAichatCodeWarn, m.picker.All)
	}

	// Filtra e seleciona um modelo específico do aichat-research.
	for _, r := range "aichat-research :: gemini:gemini-3.5-flash" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.activeAgentName() != "aichat-research" || m.activeAgentModel() != "gemini:gemini-3.5-flash" {
		t.Fatalf("expected active aichat-research with gemini:gemini-3.5-flash, got agent=%q model=%q",
			m.activeAgentName(), m.activeAgentModel())
	}
}

func TestSwitchProviderMidConversationPromptsOKOrShareContext(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	capturedPromptFile := filepath.Join(tmp, "captured_prompt.txt")

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "agy-research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Agents: []config.AgentConfig{
			{
				Name:    "agy-research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", `printf "ok-agy"`},
			},
			{
				Name:    "aichat-research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", `printf "%s" "$1" > "$2"; printf "ok-aichat"`, "_", "{{prompt}}", capturedPromptFile},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(nil)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	defer m.Cleanup()

	// Simula conversa em andamento no agy-research.
	_ = m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleUser,
		Agent:   "agy-research",
		Dir:     researchDir,
		Content: "Explique a arquitetura do marshell",
	})
	_ = m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleAgent,
		Agent:   "agy-research",
		Dir:     researchDir,
		Content: "O marshell usa Bubble Tea e separa pesquisa em ~/.marshell/docs.",
	})
	origSessID := m.session.Meta.ID

	// 1. Tentar mudar para aichat-research abre o modal de confirmação OK / SHARE CONTEXT.
	m.executeCommand("/agent aichat-research")
	if m.mode != ModeConfirmAgentSwitch {
		t.Fatalf("expected ModeConfirmAgentSwitch when switching provider mid-conversation, got %v", m.mode)
	}
	view := m.View()
	for _, want := range []string{"não vai herdar o contexto", "OK", "SHARE CONTEXT"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in switch modal view:\n%s", want, view)
		}
	}

	// Esc cancela mantendo agente e sessão atuais.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.mode != ModeNormal || m.activeAgentName() != "agy-research" || m.session.Meta.ID != origSessID {
		t.Fatalf("expected Esc to cancel switch, mode=%v agent=%s id=%s", m.mode, m.activeAgentName(), m.session.Meta.ID)
	}

	// 2. Escolher SHARE CONTEXT (Tab + Enter) cria novo teleport e prepara o contexto compartilhado.
	m.executeCommand("/agent aichat-research")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})   // seleciona SHARE CONTEXT
	m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // confirma
	if m.mode != ModeNormal || m.activeAgentName() != "aichat-research" {
		t.Fatalf("expected switched to aichat-research, mode=%v agent=%s", m.mode, m.activeAgentName())
	}
	sharedSessID := m.session.Meta.ID
	if sharedSessID == origSessID {
		t.Fatalf("expected new teleport session ID, still got %s", origSessID)
	}
	if !strings.Contains(m.pendingSharedContext, "Explique a arquitetura do marshell") {
		t.Fatalf("expected pendingSharedContext populated, got %q", m.pendingSharedContext)
	}

	// Ao enviar o primeiro prompt ao novo agente, o contexto compartilhado é entregue ao CLI.
	_, cmd := m.startAgentPrompt("aichat-research", "Continue daqui", "")
	if cmd == nil {
		t.Fatalf("expected agent cmd, errMsg=%q", m.errMsg)
	}
	// Aguarda conclusão do subprocesso sh.
	waitDrain(m.agentCh, 3*time.Second)
	m.Cleanup()
	captured, err := os.ReadFile(capturedPromptFile)
	if err != nil {
		t.Fatalf("read captured prompt: %v", err)
	}
	if !strings.Contains(string(captured), "Contexto compartilhado") ||
		!strings.Contains(string(captured), "Explique a arquitetura do marshell") ||
		!strings.Contains(string(captured), "Continue daqui") {
		t.Fatalf("expected shared context + user prompt sent to new agent, got:\n%s", string(captured))
	}
	if m.pendingSharedContext != "" {
		t.Fatalf("expected pendingSharedContext consumed after first prompt, got %q", m.pendingSharedContext)
	}

	// 3. Trocar de volta para agy-research com OK ('o') cria novo teleport SEM herdar contexto.
	m.executeCommand("/agent agy-research")
	if m.mode != ModeConfirmAgentSwitch {
		t.Fatalf("expected ModeConfirmAgentSwitch switching back aichat -> agy, got %v", m.mode)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'o'}})
	if m.mode != ModeNormal || m.activeAgentName() != "agy-research" {
		t.Fatalf("expected OK switch to agy-research, mode=%v agent=%s", m.mode, m.activeAgentName())
	}
	if m.session.Meta.ID == sharedSessID {
		t.Fatalf("expected new teleport session ID on OK, still got %s", sharedSessID)
	}
	if m.pendingSharedContext != "" {
		t.Fatalf("expected empty pendingSharedContext on OK, got %q", m.pendingSharedContext)
	}
}

func TestVistaIntegrationToggleFallbackDebounceAndPlay(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	specPath := filepath.Join(researchDir, "demo.md")
	if err := os.WriteFile(specPath, []byte("# Demo Vista\nLinha 1\nLinha 2"), 0o644); err != nil {
		t.Fatalf("write demo.md: %v", err)
	}
	workMD := filepath.Join(workDir, "work-readme.md")
	if err := os.WriteFile(workMD, []byte("# Work README\nDetalhes"), 0o644); err != nil {
		t.Fatalf("write work-readme.md: %v", err)
	}

	renderCountFile := filepath.Join(tmp, "vista_calls.txt")
	fakeVista := filepath.Join(tmp, "fake-vista")
	script := `#!/bin/sh
echo call >> "` + renderCountFile + `"
printf 'VISTA_RENDERED_MARKER\n'
cat
`
	if err := os.WriteFile(fakeVista, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake-vista: %v", err)
	}

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "agy-research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Vista: config.VistaConfig{
			Enabled:    true,
			Binary:     fakeVista,
			StaticArgs: []string{"--margin", "2"},
			PlayArgs:   []string{"--anim", "typewriter", "--fps", "30"},
		},
		Agents: []config.AgentConfig{
			{
				Name:    "agy-research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", `printf "ok"`},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(nil)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	defer m.Cleanup()

	// 1. /vista sem argumentos e sem resposta do agente abre picker fuzzy com .md de work_dir e research_dir.
	if !strings.Contains(m.renderStatusLine(), "vista") {
		t.Fatalf("expected 'vista' badge in statusline, got %q", m.renderStatusLine())
	}
	m.executeCommand("/vista")
	if m.overlay != OverlayVistaPicker || len(m.picker.All) < 2 {
		t.Fatalf("expected OverlayVistaPicker with work_dir and research_dir .md files, overlay=%v items=%+v", m.overlay, m.picker.All)
	}
	foundWork, foundDocs := false, false
	for _, it := range m.picker.All {
		if it.Label == "work-readme.md" && it.Tag == "work" {
			foundWork = true
		}
		if it.Label == "demo.md" && it.Tag == "docs" {
			foundDocs = true
		}
	}
	if !foundWork || !foundDocs {
		t.Fatalf("expected both work and docs markdown items in /vista picker, got %+v", m.picker.All)
	}
	m.picker.Close()
	m.overlay = OverlayNone

	// 2. /view demo.md renderiza com vista --static e inicia animação typewriter inline (Space conclui).
	_, viewCmd := m.executeCommand("/view demo.md")
	docTab := m.currentTab()
	if docTab.Kind != TabDoc || !strings.Contains(docTab.RawContent, "VISTA_RENDERED_MARKER") {
		t.Fatalf("expected vista --static output in TabDoc, got %q", docTab.RawContent)
	}
	if !m.twActive || viewCmd == nil {
		t.Fatalf("expected inline typewriter active on vista render, active=%v cmd=%v", m.twActive, viewCmd)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if m.twActive {
		t.Fatal("expected Space to complete inline typewriter animation")
	}

	// 3. /vista toggle alterna para glamour em tempo real e volta para vista.
	m.executeCommand("/vista toggle")
	if m.vista.Enabled() {
		t.Fatal("expected vista disabled after toggle")
	}
	if strings.Contains(docTab.RawContent, "VISTA_RENDERED_MARKER") {
		t.Fatalf("expected glamour fallback after disabling vista, got %q", docTab.RawContent)
	}
	m.executeCommand("/vista toggle")
	if !m.vista.Enabled() || !strings.Contains(docTab.RawContent, "VISTA_RENDERED_MARKER") {
		t.Fatalf("expected vista re-enabled after second toggle, enabled=%v content=%q", m.vista.Enabled(), docTab.RawContent)
	}

	// 4. Resize dispara debounce (não spawna vista imediatamente em rajadas de WindowSizeMsg).
	callsBeforeResize, _ := os.ReadFile(renderCountFile)
	_, tickCmd1 := m.Update(tea.WindowSizeMsg{Width: 110, Height: 24})
	_, tickCmd2 := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	if tickCmd1 == nil || tickCmd2 == nil {
		t.Fatal("expected debounce tick cmd on resize while vista enabled")
	}
	callsDuringResize, _ := os.ReadFile(renderCountFile)
	if string(callsDuringResize) != string(callsBeforeResize) {
		t.Fatal("expected zero vista calls during debounced resize burst")
	}
	// Mensagem de debounce obsoleta é ignorada; somente a mais recente re-renderiza.
	m.Update(vistaResizeDebounceMsg{seq: m.resizeSeq - 1})
	callsStale, _ := os.ReadFile(renderCountFile)
	if string(callsStale) != string(callsBeforeResize) {
		t.Fatal("stale debounce seq must not trigger vista render")
	}
	m.Update(vistaResizeDebounceMsg{seq: m.resizeSeq})
	callsAfterDebounce, _ := os.ReadFile(renderCountFile)
	if len(callsAfterDebounce) <= len(callsBeforeResize) {
		t.Fatal("expected vista render after latest debounce message")
	}

	// 5. Saídas de comandos shell (`ls`, `echo`, etc.) também passam pelo vista --static com typewriter no Done,
	//    mantêm busca Ctrl+f sobre o texto original, alternam para texto puro com /vista toggle e aceitam /vista (play).
	_, shellCmd := m.executeShellInput("echo texto-puro")
	if shellCmd == nil {
		t.Fatalf("expected shell cmd, errMsg=%q", m.errMsg)
	}
	shellTab := m.currentTab()
	_, shellDoneCmd := m.handleShellChunk(shellChunkMsg{runID: shellTab.ShellRunID, chunk: shell.Chunk{Text: "texto-puro\nlinha-2\n", Done: true}})
	if !strings.Contains(shellTab.RawContent, "VISTA_RENDERED_MARKER") || !strings.Contains(shellTab.RawContent, "### $ echo texto-puro") {
		t.Fatalf("expected shell output rendered via vista --static, got %q", shellTab.RawContent)
	}
	if !m.twActive || shellDoneCmd == nil {
		t.Fatalf("expected inline typewriter active on finished TabShell vista render, active=%v cmd=%v", m.twActive, shellDoneCmd)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if m.twActive {
		t.Fatal("expected Space to finish TabShell inline typewriter")
	}
	if matches := FindMatchingLines(m.activeSearchContent(), "texto-puro"); len(matches) == 0 {
		t.Fatalf("expected Ctrl+f search content to still match plain shell text, got %q", m.activeSearchContent())
	}

	// /vista sem argumentos na TabShell ativa reproduz o output do comando no vista --play.
	_, playShellCmd := m.executeCommand("/vista")
	if playShellCmd == nil {
		t.Fatalf("expected tea.ExecProcess cmd for /vista on active TabShell, errMsg=%q", m.errMsg)
	}

	// /vista toggle desliga vista na TabShell (volta para texto puro) e liga novamente.
	m.executeCommand("/vista toggle")
	if strings.Contains(shellTab.RawContent, "VISTA_RENDERED_MARKER") || !strings.Contains(shellTab.RawContent, "texto-puro") {
		t.Fatalf("expected plain text shell output when vista toggled off, got %q", shellTab.RawContent)
	}
	m.executeCommand("/vista toggle")
	if !strings.Contains(shellTab.RawContent, "VISTA_RENDERED_MARKER") {
		t.Fatalf("expected vista restored on TabShell after second toggle, got %q", shellTab.RawContent)
	}

	// 6. /vista demo.md e /vista (com resposta do agente, fora da TabShell) retornam tea.ExecProcess cmd.
	_, playFileCmd := m.executeCommand("/vista demo.md")
	if playFileCmd == nil {
		t.Fatalf("expected tea.ExecProcess cmd for /vista demo.md, errMsg=%q", m.errMsg)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
	_ = m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleAgent,
		Agent:   "agy-research",
		Dir:     researchDir,
		Content: "# Resposta Final\nTudo pronto.",
	})
	_, playReplyCmd := m.executeCommand("/vista")
	if playReplyCmd == nil {
		t.Fatalf("expected tea.ExecProcess cmd for /vista on last agent reply, errMsg=%q", m.errMsg)
	}

	// 7. Fallback silencioso para glamour/texto puro se o binário vista não existir.
	cfgMissing := *cfg
	cfgMissing.Vista.Binary = filepath.Join(tmp, "binario-inexistente")
	m2, err := NewAppModel(&cfgMissing, workDir)
	if err != nil {
		t.Fatalf("NewAppModel missing vista error: %v", err)
	}
	m2.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m2.SetModelDiscoverer(nil)
	m2.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	defer m2.Cleanup()
	m2.executeCommand("/view demo.md")
	if m2.errMsg != "" || len(FindMatchingLines(m2.currentTab().RawContent, "Demo Vista")) == 0 {
		t.Fatalf("expected silent glamour fallback when vista binary missing, err=%q content=%q", m2.errMsg, m2.currentTab().RawContent)
	}
	_, _ = m2.executeShellInput("echo fallback-ok")
	st2 := m2.currentTab()
	m2.handleShellChunk(shellChunkMsg{runID: st2.ShellRunID, chunk: shell.Chunk{Text: "fallback-ok\n", Done: true}})
	if m2.errMsg != "" || !strings.Contains(st2.RawContent, "fallback-ok") {
		t.Fatalf("expected silent plain-text shell fallback when vista binary missing, err=%q content=%q", m2.errMsg, st2.RawContent)
	}
}

func TestPageNavigationWithArrowsAndJLRerendersVista(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	var longMD strings.Builder
	longMD.WriteString("# Documento Paginado\n\n")
	for i := 1; i <= 70; i++ {
		longMD.WriteString("Linha de conteúdo numerada para testar múltiplas páginas no vista\n")
	}
	docPath := filepath.Join(researchDir, "longo.md")
	if err := os.WriteFile(docPath, []byte(longMD.String()), 0o644); err != nil {
		t.Fatalf("write longo.md: %v", err)
	}

	callCountFile := filepath.Join(tmp, "vista_page_calls.txt")
	fakeVista := filepath.Join(tmp, "fake-vista")
	script := `#!/bin/sh
echo call >> "` + callCountFile + `"
printf 'VISTA_PAGE_RENDER\n'
cat
`
	if err := os.WriteFile(fakeVista, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake-vista: %v", err)
	}

	countCalls := func() int {
		data, err := os.ReadFile(callCountFile)
		if err != nil {
			return 0
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "agy-research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Vista: config.VistaConfig{
			Enabled:  true,
			Binary:   fakeVista,
			PlayArgs: []string{"--anim", "typewriter", "--fps", "30"},
		},
		Agents: []config.AgentConfig{
			{
				Name:    "agy-research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", `printf "ok"`},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 20})
	defer m.Cleanup()

	m.executeCommand("/view longo.md")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}}) // conclui typewriter inicial

	tab := m.currentTab()
	p1 := m.tabPageInfo(tab)
	if !tab.VistaLazyActive || p1.Current != 1 || p1.Total < 3 {
		t.Fatalf("expected lazy vista with at least 3 pages starting at 1, lazy=%v page=%d/%d", tab.VistaLazyActive, p1.Current, p1.Total)
	}
	baseCalls := countCalls()

	// Na página 1, rolagem vertical (down/ctrl+d) fica travada e Left/'j' não disparam chamada extra.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlD})
	if tab.Viewport.YOffset != 0 {
		t.Fatalf("expected viewport locked at YOffset=0 in lazy vista mode, got %d", tab.Viewport.YOffset)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	if got := countCalls(); got != baseCalls {
		t.Fatalf("expected no extra vista calls at page 1 boundary, had %d now %d", baseCalls, got)
	}

	// Right arrow faz lazy load da Página 2, re-renderiza vista e reinicia typewriter.
	_, cmdRight := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	p2 := m.tabPageInfo(tab)
	if p2.Current != 2 {
		t.Fatalf("expected page 2 after Right arrow, got %d/%d", p2.Current, p2.Total)
	}
	if got := countCalls(); got != baseCalls+1 {
		t.Fatalf("expected vista re-rendered on Right arrow (calls %d -> %d)", baseCalls, got)
	}
	if !m.twActive || cmdRight == nil || tab.Viewport.YOffset != 0 {
		t.Fatalf("expected typewriter active on locked page 2, active=%v yOffset=%d cmd=%v", m.twActive, tab.Viewport.YOffset, cmdRight)
	}

	// 'l' faz lazy load da Página 3 e re-renderiza vista novamente.
	_, cmdL := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'l'}})
	p3 := m.tabPageInfo(tab)
	if p3.Current != 3 {
		t.Fatalf("expected page 3 after 'l', got %d/%d", p3.Current, p3.Total)
	}
	if got := countCalls(); got != baseCalls+2 || !m.twActive || cmdL == nil {
		t.Fatalf("expected vista re-rendered on 'l' (calls=%d want=%d, tw=%v)", got, baseCalls+2, m.twActive)
	}

	// 'j' volta para Página 2 e re-renderiza vista novamente.
	_, cmdJ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	pBack2 := m.tabPageInfo(tab)
	if pBack2.Current != 2 {
		t.Fatalf("expected page 2 after 'j', got %d/%d", pBack2.Current, pBack2.Total)
	}
	if got := countCalls(); got != baseCalls+3 || !m.twActive || cmdJ == nil {
		t.Fatalf("expected vista re-rendered on 'j' (calls=%d want=%d, tw=%v)", got, baseCalls+3, m.twActive)
	}

	// Left arrow volta para Página 1 e re-renderiza vista novamente.
	_, cmdLeft := m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	pBack1 := m.tabPageInfo(tab)
	if pBack1.Current != 1 {
		t.Fatalf("expected page 1 after Left arrow, got %d/%d", pBack1.Current, pBack1.Total)
	}
	if got := countCalls(); got != baseCalls+4 || !m.twActive || cmdLeft == nil || m.twBaseReveal != 0 {
		t.Fatalf("expected vista re-rendered on Left arrow (calls=%d want=%d, tw=%v, base=%d)", got, baseCalls+4, m.twActive, m.twBaseReveal)
	}
}

func TestVistaLazyBufferLocksPage1DuringStreaming(t *testing.T) {
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "docs")
	workDir := filepath.Join(tmp, "work")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	callCountFile := filepath.Join(tmp, "lazy_stream_calls.txt")
	lastArgsFile := filepath.Join(tmp, "lazy_stream_args.txt")
	fakeVista := filepath.Join(tmp, "fake-vista")
	script := `#!/bin/sh
echo call >> "` + callCountFile + `"
printf '%s\n' "$*" > "` + lastArgsFile + `"
cat
`
	if err := os.WriteFile(fakeVista, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake-vista: %v", err)
	}

	countCalls := func() int {
		data, err := os.ReadFile(callCountFile)
		if err != nil {
			return 0
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "agy-research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		Vista: config.VistaConfig{
			Enabled:  true,
			Binary:   fakeVista,
			PlayArgs: []string{"--anim", "typewriter", "--fps", "30"},
		},
		Agents: []config.AgentConfig{
			{
				Name:    "agy-research",
				Role:    config.RoleResearch,
				Mode:    config.ModeStream,
				Type:    "cli",
				Command: "sh",
				Args:    []string{"-c", `printf "ok"`},
			},
		},
	}

	if origWD, err := os.Getwd(); err == nil {
		t.Cleanup(func() { _ = os.Chdir(origWD) })
	}
	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.SetShellHistoryPath(filepath.Join(tmp, ".bash_history"))
	m.SetModelDiscoverer(nil)
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 16})
	defer m.Cleanup()

	_, shellCmd := m.executeShellInput("seq 1 60")
	if shellCmd == nil {
		t.Fatalf("expected shell cmd, errMsg=%q", m.errMsg)
	}
	tab := m.currentTab()

	// Chunk 1 já excede o limite da Página 1 (25 linhas para viewport ~13 linhas).
	var chunk1 strings.Builder
	for i := 1; i <= 25; i++ {
		chunk1.WriteString("ITEM_A_")
		chunk1.WriteString(strings.Repeat("0", 2))
		if i == 1 {
			chunk1.WriteString("FIRST")
		}
		if i == 25 {
			chunk1.WriteString("PAGE2_MARKER")
		}
		chunk1.WriteByte('\n')
	}
	m.handleShellChunk(shellChunkMsg{runID: tab.ShellRunID, chunk: shell.Chunk{Text: chunk1.String()}})

	if !tab.VistaLazyActive {
		t.Fatal("expected VistaLazyActive after chunk 1")
	}
	callsAfterChunk1 := countCalls()
	if callsAfterChunk1 != 1 {
		t.Fatalf("expected exactly 1 vista call for page 1, got %d", callsAfterChunk1)
	}
	if !strings.Contains(tab.RawContent, "ITEM_A_00FIRST") {
		t.Fatalf("expected page 1 content rendered, got:\n%s", tab.RawContent)
	}
	if strings.Contains(tab.RawContent, "PAGE2_MARKER") {
		t.Fatalf("page 2 content MUST NOT be rendered while locked on page 1:\n%s", tab.RawContent)
	}
	argsBytes, _ := os.ReadFile(lastArgsFile)
	if strings.TrimSpace(string(argsBytes)) != "" {
		t.Fatalf("expected vista invoked without auto-injected flags so its dotfiles take precedence, got %q", string(argsBytes))
	}

	// Chunk 2 chega com mais 35 linhas enquanto ainda está streaming:
	// - Tudo é salvo no buffer completo (tab.ShellBuf)
	// - Total de páginas cresce
	// - Terminal permanece TRAVADO na Página 1 (YOffset=0) e ZERO chamadas extras ao vista!
	tab.ShellLastVistaRender = time.Now().Add(-2 * time.Second) // garante que NÃO é apenas throttle de tempo
	var chunk2 strings.Builder
	for i := 26; i <= 60; i++ {
		chunk2.WriteString("ITEM_B_STREAM_OVERFLOW\n")
	}
	m.handleShellChunk(shellChunkMsg{runID: tab.ShellRunID, chunk: shell.Chunk{Text: chunk2.String()}})
	if got := countCalls(); got != callsAfterChunk1 {
		t.Fatalf("expected page 1 locked with zero extra vista calls during overflow streaming, had %d now %d", callsAfterChunk1, got)
	}
	if info := m.tabPageInfo(tab); info.Current != 1 || info.Total < 4 {
		t.Fatalf("expected locked on page 1 with >=4 total pages buffered, got %d/%d", info.Current, info.Total)
	}
	if tab.Viewport.YOffset != 0 {
		t.Fatalf("expected viewport locked at top (0), got %d", tab.Viewport.YOffset)
	}

	// Done também NÃO re-renderiza nem desce quando Página 1 já estava cheia e travada.
	m.handleShellChunk(shellChunkMsg{runID: tab.ShellRunID, chunk: shell.Chunk{Done: true}})
	if got := countCalls(); got != callsAfterChunk1 {
		t.Fatalf("expected Done not to re-render locked page 1, had %d now %d", callsAfterChunk1, got)
	}
	if !strings.Contains(tab.ShellBuf.String(), "ITEM_B_STREAM_OVERFLOW") {
		t.Fatal("expected full buffer preserved in tab.ShellBuf")
	}

	// Somente ao passar para a Página 2 (`→`) é que faz lazy loading e renderiza a Página 2!
	_, nextCmd := m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if nextCmd == nil || countCalls() != callsAfterChunk1+1 {
		t.Fatalf("expected lazy load of page 2 on Right arrow, calls=%d cmd=%v", countCalls(), nextCmd)
	}
	if info := m.tabPageInfo(tab); info.Current != 2 {
		t.Fatalf("expected page 2 after Right arrow, got %d/%d", info.Current, info.Total)
	}
	if strings.Contains(tab.RawContent, "ITEM_A_00FIRST") {
		t.Fatalf("page 2 should contain only page 2 slice, not page 1 start:\n%s", tab.RawContent)
	}

	// /vista toggle OFF exibe o buffer completo em texto puro sem perder nenhuma linha.
	m.executeCommand("/vista toggle")
	if tab.VistaLazyActive {
		t.Fatal("expected VistaLazyActive=false after toggle off")
	}
	if !strings.Contains(tab.RawContent, "ITEM_A_00FIRST") || !strings.Contains(tab.RawContent, "ITEM_B_STREAM_OVERFLOW") {
		t.Fatal("expected full buffered output intact after toggling vista off")
	}
}
