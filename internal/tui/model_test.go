package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marshell/internal/agent"
	"marshell/internal/config"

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

	var big strings.Builder
	for i := 0; i < 60; i++ {
		big.WriteString("linha de conteúdo para paginação\n")
	}
	m.renderedHistory = big.String()
	m.historyWidth = 98
	m.agentRunning = true
	m.agentRunID = 2
	m.agentTarget = "claude"
	m.autoScroll = true

	m.updateStreamingViewport()
	if !m.viewport.AtBottom() {
		t.Fatal("expected viewport at bottom initially")
	}

	// Usuário rola para cima: auto-scroll deve pausar.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'k'}})
	if m.autoScroll {
		t.Fatal("expected autoScroll paused after scrolling up")
	}
	savedOffset := m.viewport.YOffset

	// Novo chunk chega enquanto usuário lê página anterior.
	m.agentBuf.WriteString("novo bloco\nmais uma linha\n")
	m.updateStreamingViewport()
	if m.viewport.YOffset != savedOffset {
		t.Fatalf("expected YOffset preserved at %d while paused, got %d", savedOffset, m.viewport.YOffset)
	}

	// Usuário volta ao fim com G: auto-scroll retoma.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'G'}})
	if !m.autoScroll || !m.viewport.AtBottom() {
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
	for _, want := range []string{"[NORMAL]", "research (research)", shortenHome(researchDir), "Página "} {
		if !strings.Contains(sl, want) {
			t.Fatalf("expected %q in statusline %q", want, sl)
		}
	}

	m.executeCommand(":agent claude")
	m.mode = ModeInsert
	sl2 := m.renderStatusLine()
	for _, want := range []string{"[INSERT]", "claude (code)", shortenHome(workDir), "Página "} {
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

	// Título aparece como Label no picker :session e permite busca fuzzy pelo título.
	m.executeCommand(":session list")
	if m.overlay != OverlaySessionPicker {
		t.Fatalf("expected OverlaySessionPicker, got %v", m.overlay)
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

	// Verifica que statusline mostra o work_dir mesmo com agente research ativo.
	sl := m.renderStatusLine()
	if !strings.Contains(sl, "Y:") || !strings.Contains(sl, "projectTarget") {
		t.Fatalf("expected work_dir reflected in statusline, got %q", sl)
	}

	// Verifica que :! pwd executa no work_dir escolhido (mesmo com research ativo).
	_, cmd := m.executeCommand(":! pwd")
	if cmd == nil {
		t.Fatalf("expected shell cmd, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()
	if m.shellDir != targetDir {
		t.Fatalf("expected :! shellDir %s, got %s", targetDir, m.shellDir)
	}
}

func TestPromptBoxHiddenUntilFirstInputAndSingleGreaterPrompt(t *testing.T) {
	m, _, _ := newTestAppModel(t)

	// Antes do primeiro input: input box escondida e viewport aproveita espaço extra (height - 2).
	if m.showPromptBox() {
		t.Fatal("expected prompt box hidden before first input")
	}
	if m.viewport.Height != 28 {
		t.Fatalf("expected viewport height 28 without prompt box, got %d", m.viewport.Height)
	}
	initialView := m.View()
	if strings.Contains(initialView, "Digite um prompt...") {
		t.Fatalf("prompt box should not be rendered before first input:\n%s", initialView)
	}
	if !strings.Contains(initialView, "[NORMAL]") {
		t.Fatalf("expected statusline badges visible below viewport:\n%s", initialView)
	}

	// Ao pressionar 'i', input box aparece com apenas um "> ".
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	if !m.showPromptBox() || m.mode != ModeInsert {
		t.Fatalf("expected prompt box visible in ModeInsert, mode=%v", m.mode)
	}
	if m.viewport.Height != 23 {
		t.Fatalf("expected viewport height 23 with prompt box visible, got %d", m.viewport.Height)
	}
	promptRendered := m.promptIn.View()
	if strings.Contains(promptRendered, "❯") {
		t.Fatalf("did not expect old prompt glyph ❯ in %q", promptRendered)
	}
	if got := strings.Count(promptRendered, "> "); got != 1 {
		t.Fatalf("expected exactly one '> ' prompt in input box, got %d:\n%s", got, promptRendered)
	}

	// Esc sem digitar nada volta a esconder a input box.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.showPromptBox() {
		t.Fatal("expected prompt box hidden again after Esc with empty input")
	}

	// Primeiro input revela a input box permanentemente na sessão.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'i'}})
	for _, r := range "oi" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected agent cmd on submit, errMsg=%q", m.errMsg)
	}
	defer m.Cleanup()
	if !m.showPromptBox() || m.mode != ModeNormal {
		t.Fatalf("expected prompt box to stay visible after first input, revealed=%v mode=%v", m.promptRevealed, m.mode)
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

	// Entra em COMMAND, digita "!" e navega com Up/Down pelo histórico do terminal.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{':'}})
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
