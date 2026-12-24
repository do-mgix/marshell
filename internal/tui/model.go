package tui

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"marshell/internal/agent"
	"marshell/internal/config"
	"marshell/internal/session"
	"marshell/internal/shell"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type Mode int

const (
	ModeNormal Mode = iota
	ModeInsert
	ModeCommand
	ModeSearch
	ModeConfirmDir
)

func (m Mode) String() string {
	switch m {
	case ModeNormal:
		return "NORMAL"
	case ModeInsert:
		return "INSERT"
	case ModeCommand:
		return "COMMAND"
	case ModeSearch:
		return "SEARCH"
	case ModeConfirmDir:
		return "CONFIRM"
	default:
		return "NORMAL"
	}
}

type OverlayKind int

const (
	OverlayNone OverlayKind = iota
	OverlayShell
	OverlayDirPicker
	OverlayAgentPicker
	OverlayDispatchPicker
	OverlayViewPicker
	OverlaySessionPicker
)

type shellChunkMsg struct {
	runID int
	chunk shell.Chunk
}

type agentChunkMsg struct {
	runID int
	event agent.StreamEvent
}

type interactiveDoneMsg struct {
	agentName string
	dir       string
	duration  time.Duration
	err       error
}

const streamRenderInterval = 150 * time.Millisecond

type AppModel struct {
	cfg        *config.Config
	styles     Styles
	sessions   *session.Manager
	session    *session.Session
	dirHistory *session.DirHistory
	runners    map[string]agent.AgentRunner
	shellExec  *shell.Executor

	mode    Mode
	overlay OverlayKind

	viewport  viewport.Model
	shellView viewport.Model
	promptIn  textarea.Model
	cmdIn     textinput.Model
	picker    PickerModel
	spin      spinner.Model
	md        *MarkdownRenderer

	width  int
	height int
	ready  bool

	// Estado do viewport principal
	autoScroll      bool
	rawMainContent  string
	renderedHistory string
	historyWidth    int
	viewDocPath     string
	viewDocRawMD    string

	// Estado do overlay :!cmd (texto puro, sem Glamour)
	shellCmd        string
	shellDir        string
	shellBuf        strings.Builder
	shellRunning    bool
	shellAutoScroll bool
	shellRunID      int
	shellCh         <-chan shell.Chunk
	shellCancel     context.CancelFunc
	shellExitInfo   string

	// Estado de streaming do subagente
	agentRunning     bool
	agentRunID       int
	agentTarget      string
	agentRunDir      string
	agentCh          <-chan agent.StreamEvent
	agentCancel      context.CancelFunc
	agentBuf         strings.Builder
	agentErr         error
	streamRendered   string
	streamLastRender time.Time

	// Estado auxiliar para pickers, integração de cwd, visibilidade do prompt e confirmação de work_dir
	pendingDispatchAgent string
	pendingWorkDir       string
	cwdFile              string
	promptRevealed       bool

	// Histórico compartilhado do terminal para :!cmd
	shellHistPath    string
	shellHistCache   []string
	shellHistMatches []string
	shellHistIdx     int
	shellHistDraft   string

	// Busca no buffer ativo (/ + n/N)
	searchQuery string
	searchLines []int
	searchIdx   int

	statusMsg string
	errMsg    string
}

func NewAppModel(cfg *config.Config, startWorkDir string) (*AppModel, error) {
	if startWorkDir == "" {
		if cfg.DefaultWorkDir != "" {
			startWorkDir = cfg.DefaultWorkDir
		} else if wd, err := os.Getwd(); err == nil {
			startWorkDir = wd
		}
	}
	startWorkDir = config.ExpandPath(startWorkDir)

	mgr, err := session.NewManager(cfg.SessionsDir)
	if err != nil {
		return nil, err
	}

	// Garante um GEMINI.md mínimo no research_dir (Dir X) sem sobrescrever se já existir.
	_, _, _ = config.EnsureResearchInstructions(cfg.ResearchDir)

	activeAgent := cfg.DefaultAgent
	if activeAgent == "" && len(cfg.Agents) > 0 {
		activeAgent = cfg.Agents[0].Name
	}

	sess, err := mgr.New(cfg.ResearchDir, startWorkDir, activeAgent)
	if err != nil {
		return nil, err
	}

	histPath := filepath.Join(filepath.Dir(cfg.SessionsDir), "dir_history.json")
	dirHistory := session.NewDirHistory(histPath)
	_ = dirHistory.Record(startWorkDir)
	if startWorkDir != "" {
		_ = os.Chdir(startWorkDir)
	}

	runners := make(map[string]agent.AgentRunner, len(cfg.Agents))
	for _, ac := range cfg.Agents {
		runners[ac.Name] = agent.NewCLIRunner(ac)
	}

	ta := textarea.New()
	ta.Placeholder = "Digite um prompt... (Esc volta para NORMAL)"
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.EndOfBufferCharacter = ' '
	ta.SetPromptFunc(2, func(lineIdx int) string {
		if lineIdx == 0 {
			return "> "
		}
		return "  "
	})
	ta.Blur()

	ci := textinput.New()
	ci.CharLimit = 512
	ci.Prompt = ":"
	ci.Blur()

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	m := &AppModel{
		cfg:             cfg,
		styles:          DefaultStyles(),
		sessions:        mgr,
		session:         sess,
		dirHistory:      dirHistory,
		runners:         runners,
		shellExec:       shell.NewExecutor(),
		mode:            ModeNormal,
		overlay:         OverlayNone,
		viewport:        viewport.New(80, 20),
		shellView:       viewport.New(80, 20),
		promptIn:        ta,
		cmdIn:           ci,
		picker:          NewPickerModel(),
		spin:            sp,
		md:              NewMarkdownRenderer(78),
		autoScroll:      true,
		shellAutoScroll: true,
		shellHistPath:   shell.ResolveHistoryPath(),
		shellHistIdx:    -1,
		statusMsg:       fmt.Sprintf("Sessão %s pronta. i=INSERT | :=COMMAND | Ctrl+p=:dir | :help", sess.Meta.ID),
	}
	m.refreshMainView(true)
	return m, nil
}

// Cleanup cancela quaisquer processos filhos ativos (subagentes ou :!cmd) e aguarda
// brevemente o encerramento do process group para evitar processos órfãos ao sair.
func (m *AppModel) Cleanup() {
	m.persistCwdFile()
	if m.agentCancel != nil {
		m.agentCancel()
		m.agentCancel = nil
		if m.agentCh != nil {
			waitDrain(m.agentCh, 700*time.Millisecond)
		}
		m.agentRunning = false
	}
	if m.shellCancel != nil {
		m.shellCancel()
		m.shellCancel = nil
		if m.shellCh != nil {
			waitDrain(m.shellCh, 700*time.Millisecond)
		}
		m.shellRunning = false
	}
}

func waitDrain[T any](ch <-chan T, timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-timer.C:
			return
		}
	}
}

func (m *AppModel) Init() tea.Cmd {
	return nil
}

func (m *AppModel) currentAgentConfig() *config.AgentConfig {
	if m.session != nil {
		if a, ok := m.cfg.FindAgent(m.session.Meta.ActiveAgent); ok {
			return a
		}
	}
	return m.cfg.DefaultAgentConfig()
}

func (m *AppModel) activeAgentName() string {
	if m.session != nil && m.session.Meta.ActiveAgent != "" {
		return m.session.Meta.ActiveAgent
	}
	return m.cfg.DefaultAgent
}

func (m *AppModel) activeDir() string {
	if a := m.currentAgentConfig(); a != nil && a.Role == config.RoleResearch {
		return m.session.Meta.ResearchDir
	}
	return m.session.Meta.WorkDir
}

// WorkDir retorna o diretório de trabalho atual (Dir Y).
func (m *AppModel) WorkDir() string {
	if m.session == nil {
		return ""
	}
	return m.session.Meta.WorkDir
}

// SetCwdFile configura um arquivo onde o work_dir atual será gravado para integração
// de `cd` com o shell pai (via wrapper `marshell -shell-init`).
func (m *AppModel) SetCwdFile(path string) {
	m.cwdFile = strings.TrimSpace(path)
	m.persistCwdFile()
}

// SetShellHistoryPath define um caminho customizado para o arquivo de histórico de :!cmd.
func (m *AppModel) SetShellHistoryPath(path string) {
	m.shellHistPath = strings.TrimSpace(path)
	m.shellHistCache = nil
	m.resetShellHistoryNav()
}

func (m *AppModel) showPromptBox() bool {
	return m.promptRevealed || m.mode == ModeInsert
}

func (m *AppModel) persistCwdFile() {
	if m.cwdFile == "" || m.session == nil || m.session.Meta.WorkDir == "" {
		return
	}
	_ = os.WriteFile(m.cwdFile, []byte(m.session.Meta.WorkDir+"\n"), 0o600)
}

func (m *AppModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		m.relayout()
		return m, nil

	case shellChunkMsg:
		return m.handleShellChunk(msg)

	case agentChunkMsg:
		return m.handleAgentChunk(msg)

	case interactiveDoneMsg:
		return m.handleInteractiveDone(msg)

	case spinner.TickMsg:
		if m.agentRunning || m.shellRunning {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m.handleCtrlC()
		}

		// Prompt explícito de confirmação de mudança de work_dir tem prioridade.
		if m.mode == ModeConfirmDir {
			return m.updateConfirmDir(msg)
		}

		// Pickers fuzzy (Telescope) capturam teclado até Enter ou Esc.
		if m.isPickerOverlay() {
			return m.updatePicker(msg)
		}

		switch m.mode {
		case ModeInsert:
			return m.updateInsert(msg)
		case ModeCommand:
			return m.updateCommand(msg)
		case ModeSearch:
			return m.updateSearch(msg)
		default:
			return m.updateNormal(msg)
		}
	}

	return m, nil
}

func (m *AppModel) isPickerOverlay() bool {
	switch m.overlay {
	case OverlayDirPicker, OverlayAgentPicker, OverlayDispatchPicker, OverlayViewPicker, OverlaySessionPicker:
		return true
	default:
		return false
	}
}

func (m *AppModel) handleCtrlC() (tea.Model, tea.Cmd) {
	if m.overlay == OverlayShell && m.shellRunning && m.shellCancel != nil {
		m.shellCancel()
		m.shellCancel = nil
		m.shellRunning = false
		m.statusMsg = "Comando :! cancelado via Ctrl+c."
		return m, nil
	}
	if m.agentRunning && m.agentCancel != nil {
		m.agentCancel()
		m.agentCancel = nil
		m.statusMsg = fmt.Sprintf("Cancelando execução de %s...", m.agentTarget)
		return m, nil
	}
	m.Cleanup()
	return m, tea.Quit
}

func (m *AppModel) relayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}

	// Layout principal:
	// Sem promptBox (antes do primeiro input): viewport + 1 statusline + 1 bottomBar
	// Com promptBox: viewport + 5 promptBox + 1 statusline + 1 bottomBar
	vpReserved := 2
	if m.showPromptBox() {
		vpReserved = 7
	}
	vpHeight := max(3, m.height-vpReserved)
	m.viewport.Width = m.width
	m.viewport.Height = vpHeight

	// Layout do overlay :!cmd:
	// 1 statusline + 1 header + shellView + 1 bottomBar
	shellHeight := max(3, m.height-3)
	m.shellView.Width = m.width
	m.shellView.Height = shellHeight

	m.promptIn.SetWidth(max(10, m.width-4))
	m.cmdIn.Width = max(10, m.width-4)

	mdWidth := max(20, m.width-2)
	if m.historyWidth != mdWidth {
		m.md.SetWidth(mdWidth)
		m.historyWidth = 0 // força re-render do cache na nova largura
		m.refreshMainView(false)
	}
}

func (m *AppModel) activeViewport() *viewport.Model {
	if m.overlay == OverlayShell {
		return &m.shellView
	}
	return &m.viewport
}

func (m *AppModel) activeSearchContent() string {
	if m.overlay == OverlayShell {
		return m.shellBuf.String()
	}
	return m.rawMainContent
}

func (m *AppModel) syncActiveAutoScroll() {
	if m.overlay == OverlayShell {
		m.shellAutoScroll = m.shellView.AtBottom()
	} else {
		m.autoScroll = m.viewport.AtBottom()
	}
}

func (m *AppModel) updateNormal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	vp := m.activeViewport()

	switch msg.String() {
	case "j", "down":
		vp.LineDown(1)
		m.syncActiveAutoScroll()
	case "k", "up":
		vp.LineUp(1)
		m.syncActiveAutoScroll()
	case "ctrl+d":
		vp.HalfPageDown()
		m.syncActiveAutoScroll()
	case "ctrl+u":
		vp.HalfPageUp()
		m.syncActiveAutoScroll()
	case "ctrl+f", "pgdown":
		vp.PageDown()
		m.syncActiveAutoScroll()
	case "ctrl+b", "pgup":
		vp.PageUp()
		m.syncActiveAutoScroll()
	case "g":
		vp.GotoTop()
		m.syncActiveAutoScroll()
	case "G":
		vp.GotoBottom()
		m.syncActiveAutoScroll()
	case "n":
		m.jumpSearch(1)
	case "N":
		m.jumpSearch(-1)
	case "/":
		m.mode = ModeSearch
		m.errMsg = ""
		m.cmdIn.Prompt = "/"
		m.cmdIn.SetValue("")
		m.cmdIn.Focus()
		return m, textinput.Blink
	case "i":
		if m.overlay == OverlayShell {
			return m, nil
		}
		m.mode = ModeInsert
		m.errMsg = ""
		m.relayout()
		m.promptIn.Focus()
		return m, textarea.Blink
	case ":":
		m.mode = ModeCommand
		m.errMsg = ""
		m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		m.resetShellHistoryNav()
		m.cmdIn.Prompt = ":"
		m.cmdIn.SetValue("")
		m.cmdIn.Focus()
		return m, textinput.Blink
	case "ctrl+p":
		if m.overlay == OverlayShell {
			return m, nil
		}
		return m, m.openDirPicker()
	case "esc":
		m.errMsg = ""
		if m.overlay == OverlayShell {
			if m.shellRunning && m.shellCancel != nil {
				m.shellCancel()
				m.shellCancel = nil
				m.shellRunning = false
			}
			m.overlay = OverlayNone
			m.statusMsg = "Overlay :! fechado."
			return m, nil
		}
		if m.viewDocPath != "" {
			m.viewDocPath = ""
			m.viewDocRawMD = ""
			m.refreshMainView(false)
			m.statusMsg = "Retornou para a conversa."
		}
	}
	return m, nil
}

func (m *AppModel) updateInsert(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "esc" {
		m.mode = ModeNormal
		m.promptIn.Blur()
		if strings.TrimSpace(m.promptIn.Value()) != "" {
			m.promptRevealed = true
		}
		m.relayout()
		return m, nil
	}

	if m.isSubmitKey(msg) {
		text := strings.TrimSpace(m.promptIn.Value())
		if text == "" {
			return m, nil
		}
		m.promptIn.Reset()
		m.mode = ModeNormal
		m.promptIn.Blur()
		m.promptRevealed = true
		m.relayout()
		return m.startAgentPrompt(m.activeAgentName(), text, "")
	}

	if m.cfg.SubmitKey == "enter" && msg.String() == "alt+enter" {
		m.promptIn.InsertString("\n")
		return m, nil
	}

	var cmd tea.Cmd
	m.promptIn, cmd = m.promptIn.Update(msg)
	return m, cmd
}

func (m *AppModel) isSubmitKey(msg tea.KeyMsg) bool {
	key := msg.String()
	switch m.cfg.SubmitKey {
	case "ctrl+s":
		return key == "ctrl+s"
	case "ctrl+enter":
		return key == "ctrl+enter" || key == "ctrl+j"
	default:
		return key == "enter"
	}
}

func (m *AppModel) updateCommand(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = ModeNormal
		m.cmdIn.Blur()
		m.cmdIn.SetValue("")
		m.resetShellHistoryNav()
		return m, nil
	case "enter":
		raw := m.cmdIn.Value()
		m.mode = ModeNormal
		m.cmdIn.Blur()
		m.cmdIn.SetValue("")
		m.resetShellHistoryNav()
		return m.executeCommand(raw)
	case "up", "ctrl+p":
		if strings.HasPrefix(strings.TrimLeft(m.cmdIn.Value(), " \t"), "!") {
			m.navigateShellHistory(-1)
			return m, nil
		}
	case "down", "ctrl+n":
		if m.shellHistIdx >= 0 || strings.HasPrefix(strings.TrimLeft(m.cmdIn.Value(), " \t"), "!") {
			m.navigateShellHistory(1)
			return m, nil
		}
	}
	prev := m.cmdIn.Value()
	var cmd tea.Cmd
	m.cmdIn, cmd = m.cmdIn.Update(msg)
	if m.cmdIn.Value() != prev {
		m.resetShellHistoryNav()
	}
	return m, cmd
}

func (m *AppModel) resetShellHistoryNav() {
	m.shellHistIdx = -1
	m.shellHistDraft = ""
	m.shellHistMatches = nil
}

func (m *AppModel) navigateShellHistory(delta int) {
	if m.shellHistIdx == -1 {
		if delta >= 0 {
			return
		}
		if len(m.shellHistCache) == 0 {
			m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		}
		m.shellHistDraft = m.cmdIn.Value()
		prefix := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.shellHistDraft), "!"))
		var matches []string
		for _, entry := range m.shellHistCache {
			if prefix == "" || strings.HasPrefix(entry, prefix) {
				matches = append(matches, entry)
			}
		}
		if len(matches) == 0 {
			return
		}
		m.shellHistMatches = matches
		m.shellHistIdx = len(matches) - 1
		m.cmdIn.SetValue("! " + matches[m.shellHistIdx])
		m.cmdIn.CursorEnd()
		return
	}

	next := m.shellHistIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.shellHistMatches) {
		draft := m.shellHistDraft
		m.resetShellHistoryNav()
		m.cmdIn.SetValue(draft)
		m.cmdIn.CursorEnd()
		return
	}
	m.shellHistIdx = next
	m.cmdIn.SetValue("! " + m.shellHistMatches[m.shellHistIdx])
	m.cmdIn.CursorEnd()
}

func (m *AppModel) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = ModeNormal
		m.cmdIn.Blur()
		m.cmdIn.SetValue("")
		return m, nil
	case "enter":
		q := strings.TrimSpace(m.cmdIn.Value())
		m.mode = ModeNormal
		m.cmdIn.Blur()
		m.cmdIn.SetValue("")
		m.runSearch(q)
		return m, nil
	}
	var cmd tea.Cmd
	m.cmdIn, cmd = m.cmdIn.Update(msg)
	return m, cmd
}

func (m *AppModel) updateConfirmDir(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "y":
		target := m.pendingWorkDir
		m.pendingWorkDir = ""
		m.mode = ModeNormal
		if err := m.applyWorkDir(target); err != nil {
			m.errMsg = err.Error()
		} else {
			m.statusMsg = fmt.Sprintf("work_dir alterado para %s", shortenHome(target))
		}
	case "n", "esc":
		declined := m.pendingWorkDir
		m.pendingWorkDir = ""
		m.mode = ModeNormal
		m.statusMsg = fmt.Sprintf("Troca para %s recusada; mantido %s.", shortenHome(declined), shortenHome(m.session.Meta.WorkDir))
	}
	return m, nil
}

func (m *AppModel) runSearch(q string) {
	m.searchQuery = q
	m.searchLines = FindMatchingLines(m.activeSearchContent(), q)
	m.searchIdx = 0
	if len(m.searchLines) == 0 {
		m.errMsg = fmt.Sprintf("Nenhuma ocorrência para %q", q)
		return
	}
	m.errMsg = ""
	vp := m.activeViewport()
	vp.SetYOffset(m.searchLines[0])
	m.syncActiveAutoScroll()
	m.statusMsg = fmt.Sprintf("Busca %q: 1/%d", q, len(m.searchLines))
}

func (m *AppModel) jumpSearch(delta int) {
	if len(m.searchLines) == 0 {
		if m.searchQuery != "" {
			m.errMsg = fmt.Sprintf("Nenhuma ocorrência para %q", m.searchQuery)
		}
		return
	}
	m.searchIdx = (m.searchIdx + delta + len(m.searchLines)) % len(m.searchLines)
	vp := m.activeViewport()
	vp.SetYOffset(m.searchLines[m.searchIdx])
	m.syncActiveAutoScroll()
	m.statusMsg = fmt.Sprintf("Busca %q: %d/%d", m.searchQuery, m.searchIdx+1, len(m.searchLines))
}

func (m *AppModel) executeCommand(raw string) (tea.Model, tea.Cmd) {
	cmd, err := ParseCommand(raw)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.errMsg = ""

	switch cmd.Kind {
	case CmdQuit:
		m.Cleanup()
		return m, tea.Quit

	case CmdHelp:
		m.overlay = OverlayNone
		m.viewDocPath = "[ajuda]"
		m.viewDocRawMD = m.welcomeMarkdown()
		m.refreshMainView(true)
		m.statusMsg = "Ajuda exibida (Esc volta para a conversa)."
		return m, nil

	case CmdShell:
		return m.startShellCommand(cmd.ShellCmd)

	case CmdDir:
		if cmd.DirPath == "" {
			return m, m.openDirPicker()
		}
		target := config.ExpandPath(cmd.DirPath)
		if !filepath.IsAbs(target) {
			target = filepath.Join(m.session.Meta.WorkDir, target)
		}
		if err := m.applyWorkDir(target); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.statusMsg = fmt.Sprintf("work_dir alterado para %s", shortenHome(target))
		return m, nil

	case CmdAgent:
		if cmd.AgentName == "" {
			return m, m.openAgentPicker()
		}
		if err := m.switchAgent(cmd.AgentName); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		return m, nil

	case CmdDispatch:
		if _, ok := m.runners[cmd.AgentName]; !ok {
			m.errMsg = fmt.Sprintf("agente %q não configurado", cmd.AgentName)
			return m, nil
		}
		if cmd.FilePath == "" {
			m.pendingDispatchAgent = cmd.AgentName
			return m, m.openMarkdownPicker(OverlayDispatchPicker, fmt.Sprintf("Dispatch (%s) — escolha um .md", cmd.AgentName))
		}
		return m.dispatchMarkdown(cmd.AgentName, cmd.FilePath)

	case CmdView:
		if cmd.FilePath == "" {
			return m, m.openMarkdownPicker(OverlayViewPicker, "Visualizar arquivo .md (Dir X)")
		}
		return m.openMarkdownView(cmd.FilePath)

	case CmdReset:
		return m.handleReset()

	case CmdSession:
		return m.handleSessionCommand(cmd)
	}

	return m, nil
}

// --- Fase 3: Executor :!cmd em texto puro ---

func (m *AppModel) startShellCommand(command string) (tea.Model, tea.Cmd) {
	if m.shellRunning && m.shellCancel != nil {
		m.shellCancel()
		m.shellCancel = nil
	}

	_ = shell.AppendHistory(m.shellHistPath, command)
	m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)

	dir := m.session.Meta.WorkDir
	if dir == "" {
		dir = m.activeDir()
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := m.shellExec.RunStream(ctx, dir, command)
	if err != nil {
		cancel()
		m.errMsg = err.Error()
		return m, nil
	}

	m.shellRunID++
	m.shellCmd = command
	m.shellDir = dir
	m.shellBuf.Reset()
	m.shellRunning = true
	m.shellAutoScroll = true
	m.shellCh = ch
	m.shellCancel = cancel
	m.shellExitInfo = "executando..."
	m.overlay = OverlayShell

	m.shellView.SetContent("(executando...)")
	m.shellView.GotoTop()
	m.statusMsg = fmt.Sprintf("Executando :! %s em %s (Esc fecha, Ctrl+c cancela)", command, shortenHome(dir))

	return m, waitShellChunk(m.shellRunID, ch)
}

func waitShellChunk(runID int, ch <-chan shell.Chunk) tea.Cmd {
	return func() tea.Msg {
		chunk, ok := <-ch
		if !ok {
			return shellChunkMsg{runID: runID, chunk: shell.Chunk{Done: true}}
		}
		return shellChunkMsg{runID: runID, chunk: chunk}
	}
}

func (m *AppModel) handleShellChunk(msg shellChunkMsg) (tea.Model, tea.Cmd) {
	if msg.runID != m.shellRunID {
		return m, nil
	}
	if msg.chunk.Text != "" {
		m.shellBuf.WriteString(msg.chunk.Text)
		m.updateShellViewport()
	}
	if msg.chunk.Done {
		m.shellRunning = false
		if m.shellCancel != nil {
			m.shellCancel()
			m.shellCancel = nil
		}
		if m.shellBuf.Len() == 0 {
			m.shellBuf.WriteString("(sem saída)")
		}
		if msg.chunk.Err != nil {
			m.shellExitInfo = fmt.Sprintf("exit %d (%s)", msg.chunk.ExitCode, msg.chunk.Duration.Round(time.Millisecond))
		} else {
			m.shellExitInfo = fmt.Sprintf("exit 0 (%s)", msg.chunk.Duration.Round(time.Millisecond))
		}
		m.updateShellViewport()
		m.statusMsg = fmt.Sprintf(":! %s concluído (%s) — Esc fecha", m.shellCmd, m.shellExitInfo)
		return m, nil
	}
	return m, waitShellChunk(m.shellRunID, m.shellCh)
}

func (m *AppModel) updateShellViewport() {
	wasAtBottom := m.shellView.AtBottom()
	m.shellView.SetContent(m.shellBuf.String())
	if m.shellAutoScroll || wasAtBottom {
		m.shellView.GotoBottom()
	}
}

// --- Fase 4: Pickers fuzzy estilo Telescope ---

func (m *AppModel) openDirPicker() tea.Cmd {
	cands := session.CollectDirectoryCandidates(m.cfg.FavoriteDirs, m.dirHistory.List(), m.session.Meta.WorkDir)
	items := make([]PickerItem, 0, len(cands))
	for _, c := range cands {
		items = append(items, PickerItem{
			Label: shortenHome(c.Path),
			Value: c.Path,
			Tag:   c.Tag,
		})
	}
	m.overlay = OverlayDirPicker
	return m.picker.Open("Telescope :dir — Selecionar work_dir (Dir Y)", items)
}

func (m *AppModel) openAgentPicker() tea.Cmd {
	items := make([]PickerItem, 0, len(m.cfg.Agents))
	for _, a := range m.cfg.Agents {
		tag := fmt.Sprintf("%s/%s", a.Role, a.Mode)
		if a.Name == m.activeAgentName() {
			tag += "*"
		}
		items = append(items, PickerItem{
			Label:  a.Name,
			Value:  a.Name,
			Tag:    tag,
			Detail: a.Description,
		})
	}
	m.overlay = OverlayAgentPicker
	return m.picker.Open("Selecionar Agente (:agent)", items)
}

func (m *AppModel) openMarkdownPicker(kind OverlayKind, title string) tea.Cmd {
	skipInstructions := kind == OverlayDispatchPicker
	files := collectMarkdownFiles(m.session.Meta.ResearchDir, skipInstructions)
	items := make([]PickerItem, 0, len(files))
	for _, f := range files {
		rel, err := filepath.Rel(m.session.Meta.ResearchDir, f)
		if err != nil {
			rel = filepath.Base(f)
		}
		items = append(items, PickerItem{
			Label: rel,
			Value: f,
			Tag:   "md",
		})
	}
	m.overlay = kind
	return m.picker.Open(title, items)
}

func (m *AppModel) openSessionPicker() tea.Cmd {
	metas, err := m.sessions.List()
	if err != nil {
		m.errMsg = err.Error()
		return nil
	}
	items := make([]PickerItem, 0, len(metas))
	for _, meta := range metas {
		tag := meta.ActiveAgent
		if meta.ID == m.session.Meta.ID {
			tag += "*"
		}
		detail := fmt.Sprintf("%s • %s", shortenHome(meta.WorkDir), meta.UpdatedAt.Format("02/01 15:04"))
		if meta.HasTitle() {
			detail = fmt.Sprintf("%s • %s", meta.ID, detail)
		} else {
			detail = fmt.Sprintf("sem título • %s", detail)
		}
		items = append(items, PickerItem{
			Label:  meta.DisplayTitle(),
			Value:  meta.ID,
			Tag:    tag,
			Detail: detail,
		})
	}
	m.overlay = OverlaySessionPicker
	return m.picker.Open("Sessões persistidas (:session)", items)
}

func (m *AppModel) updatePicker(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	item, ok, cancelled, cmd := m.picker.Update(msg)
	if cancelled {
		m.picker.Close()
		m.overlay = OverlayNone
		m.pendingDispatchAgent = ""
		return m, nil
	}
	if !ok {
		return m, cmd
	}

	kind := m.overlay
	m.picker.Close()
	m.overlay = OverlayNone

	switch kind {
	case OverlayDirPicker:
		if err := m.applyWorkDir(item.Value); err != nil {
			m.errMsg = err.Error()
		} else {
			m.statusMsg = fmt.Sprintf("work_dir alterado para %s", shortenHome(item.Value))
		}
	case OverlayAgentPicker:
		if err := m.switchAgent(item.Value); err != nil {
			m.errMsg = err.Error()
		}
	case OverlayDispatchPicker:
		targetAgent := m.pendingDispatchAgent
		m.pendingDispatchAgent = ""
		return m.dispatchMarkdown(targetAgent, item.Value)
	case OverlayViewPicker:
		return m.openMarkdownView(item.Value)
	case OverlaySessionPicker:
		return m.loadSessionByID(item.Value)
	}
	return m, nil
}

// --- Fase 5: Subagentes (AgentRunner), :dispatch, :reset e :session ---

func (m *AppModel) applyWorkDir(target string) error {
	target = filepath.Clean(config.ExpandPath(target))
	info, err := os.Stat(target)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("diretório inválido: %s", target)
	}
	if err := os.Chdir(target); err != nil {
		return fmt.Errorf("erro ao mudar diretório para %s: %w", target, err)
	}
	m.session.Meta.WorkDir = target
	_ = m.dirHistory.Record(target)
	_ = m.sessions.SaveMeta(m.session)
	m.persistCwdFile()
	if m.viewDocPath == "" && len(m.session.Messages) == 0 {
		m.historyWidth = 0
		m.refreshMainView(false)
	}
	return nil
}

func (m *AppModel) switchAgent(name string) error {
	ac, ok := m.cfg.FindAgent(name)
	if !ok {
		return fmt.Errorf("agente %q não configurado", name)
	}
	m.session.Meta.ActiveAgent = ac.Name
	_ = m.sessions.SaveMeta(m.session)
	m.statusMsg = fmt.Sprintf("Agente ativo: %s (%s) — dir: %s", ac.Name, ac.Role, shortenHome(m.activeDir()))
	return nil
}

func (m *AppModel) resolveMarkdownPath(rawPath string) string {
	p := config.ExpandPath(rawPath)
	if filepath.IsAbs(p) {
		return p
	}
	inResearch := filepath.Join(m.session.Meta.ResearchDir, p)
	if _, err := os.Stat(inResearch); err == nil {
		return inResearch
	}
	return filepath.Join(m.session.Meta.WorkDir, p)
}

func (m *AppModel) openMarkdownView(rawPath string) (tea.Model, tea.Cmd) {
	p := m.resolveMarkdownPath(rawPath)
	data, err := os.ReadFile(p)
	if err != nil {
		m.errMsg = fmt.Sprintf("erro ao abrir %s: %v", p, err)
		return m, nil
	}
	m.viewDocPath = p
	m.viewDocRawMD = string(data)
	m.refreshMainView(true)
	m.statusMsg = fmt.Sprintf("Visualizando %s (Esc volta para a conversa).", shortenHome(p))
	return m, nil
}

func (m *AppModel) dispatchMarkdown(agentName, rawPath string) (tea.Model, tea.Cmd) {
	ac, ok := m.cfg.FindAgent(agentName)
	if !ok {
		m.errMsg = fmt.Sprintf("agente %q não configurado", agentName)
		return m, nil
	}
	specPath := m.resolveMarkdownPath(rawPath)
	data, err := os.ReadFile(specPath)
	if err != nil {
		m.errMsg = fmt.Sprintf("erro ao ler spec %s: %v", specPath, err)
		return m, nil
	}

	m.session.Meta.ActiveAgent = ac.Name
	_ = m.sessions.SaveMeta(m.session)

	prompt := fmt.Sprintf("Execute o plano/spec descrito em `%s` no diretório de trabalho `%s`.\n\n---\n\n%s",
		specPath, m.session.Meta.WorkDir, string(data))

	return m.startAgentPrompt(ac.Name, prompt, specPath)
}

func (m *AppModel) startAgentPrompt(agentName, prompt, specFile string) (tea.Model, tea.Cmd) {
	if m.agentRunning {
		m.errMsg = fmt.Sprintf("agente %s ainda está em execução (use Ctrl+c para cancelar)", m.agentTarget)
		return m, nil
	}

	runner, ok := m.runners[agentName]
	if !ok {
		m.errMsg = fmt.Sprintf("agente %q não encontrado", agentName)
		return m, nil
	}
	ac, _ := m.cfg.FindAgent(agentName)

	runDir := m.session.Meta.WorkDir
	if runner.Role() == agent.RoleResearch && specFile == "" {
		runDir = m.session.Meta.ResearchDir
	}

	configuredCtx := ""
	if ac != nil {
		configuredCtx = ac.ContextPath
	}
	ctxFile := m.sessions.ContextFilePath(m.session, agentName, configuredCtx)

	displayPrompt := prompt
	if specFile != "" {
		displayPrompt = fmt.Sprintf("[dispatch -> %s | spec: %s]\n\n%s", agentName, shortenHome(specFile), prompt)
	}
	m.promptRevealed = true
	m.relayout()
	if err := m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleUser,
		Agent:   agentName,
		Dir:     runDir,
		Content: displayPrompt,
	}); err != nil {
		m.errMsg = fmt.Sprintf("erro ao salvar mensagem: %v", err)
		return m, nil
	}

	req := agent.RunRequest{
		Prompt:      prompt,
		Dir:         runDir,
		ResearchDir: m.session.Meta.ResearchDir,
		WorkDir:     m.session.Meta.WorkDir,
		ContextFile: ctxFile,
		SpecFile:    specFile,
		SessionID:   m.session.Meta.ID,
	}

	// Modo interativo: pausa a TUI e entrega TTY limpo via tea.ExecProcess.
	if runner.Mode() == agent.ModeInteractive {
		execCmd, err := runner.BuildInteractiveCmd(req)
		if err != nil {
			_ = m.sessions.AppendMessage(m.session, session.Message{
				Role:    session.RoleSystem,
				Agent:   agentName,
				Dir:     runDir,
				Content: fmt.Sprintf("Falha ao preparar modo interativo de `%s`: %v", agentName, err),
			})
			m.historyWidth = 0
			m.viewDocPath = ""
			m.refreshMainView(false)
			m.errMsg = err.Error()
			return m, nil
		}

		m.viewDocPath = ""
		m.viewDocRawMD = ""
		m.historyWidth = 0
		m.refreshMainView(false)
		m.statusMsg = fmt.Sprintf("Sessão interativa de %s em %s...", agentName, shortenHome(execCmd.Dir))
		startedAt := time.Now()
		effectiveDir := execCmd.Dir
		return m, tea.ExecProcess(execCmd, func(err error) tea.Msg {
			return interactiveDoneMsg{
				agentName: agentName,
				dir:       effectiveDir,
				duration:  time.Since(startedAt),
				err:       err,
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := runner.RunStream(ctx, req)
	if err != nil {
		cancel()
		_ = m.sessions.AppendMessage(m.session, session.Message{
			Role:    session.RoleSystem,
			Agent:   agentName,
			Dir:     runDir,
			Content: fmt.Sprintf("Falha ao iniciar agente `%s`: %v", agentName, err),
		})
		m.historyWidth = 0
		m.viewDocPath = ""
		m.refreshMainView(false)
		m.errMsg = err.Error()
		return m, nil
	}

	m.viewDocPath = ""
	m.viewDocRawMD = ""
	m.agentRunID++
	m.agentRunning = true
	m.agentTarget = agentName
	m.agentRunDir = runDir
	m.agentCh = ch
	m.agentCancel = cancel
	m.agentBuf.Reset()
	m.agentErr = nil
	m.streamRendered = ""
	m.streamLastRender = time.Time{}
	m.autoScroll = true
	m.historyWidth = 0
	m.refreshMainView(false)
	m.statusMsg = fmt.Sprintf("Executando %s em %s... (Ctrl+c cancela)", agentName, shortenHome(runDir))

	return m, tea.Batch(waitAgentChunk(m.agentRunID, ch), m.spin.Tick)
}

func (m *AppModel) handleInteractiveDone(msg interactiveDoneMsg) (tea.Model, tea.Cmd) {
	dur := msg.duration.Round(time.Millisecond)
	var content string
	if msg.err != nil {
		content = fmt.Sprintf("Sessão interativa com `%s` em `%s` encerrada com erro após %s: `%v`",
			msg.agentName, shortenHome(msg.dir), dur, msg.err)
		m.errMsg = msg.err.Error()
	} else {
		content = fmt.Sprintf("Sessão interativa com `%s` em `%s` concluída (%s).",
			msg.agentName, shortenHome(msg.dir), dur)
		m.errMsg = ""
		m.statusMsg = fmt.Sprintf("%s (interativo) retornou ao marshell (%s).", msg.agentName, dur)
	}
	_ = m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleAgent,
		Agent:   msg.agentName,
		Dir:     msg.dir,
		Content: content,
	})
	m.historyWidth = 0
	m.refreshMainView(false)
	return m, nil
}

func waitAgentChunk(runID int, ch <-chan agent.StreamEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return agentChunkMsg{runID: runID, event: agent.StreamEvent{Type: agent.EventDone}}
		}
		return agentChunkMsg{runID: runID, event: ev}
	}
}

func (m *AppModel) handleAgentChunk(msg agentChunkMsg) (tea.Model, tea.Cmd) {
	if msg.runID != m.agentRunID {
		return m, nil
	}
	switch msg.event.Type {
	case agent.EventChunk:
		if msg.event.Text != "" {
			m.agentBuf.WriteString(msg.event.Text)
			if m.viewDocPath == "" {
				m.updateStreamingViewport()
			}
		}
		return m, waitAgentChunk(m.agentRunID, m.agentCh)

	case agent.EventErr:
		m.agentErr = msg.event.Err
		return m, waitAgentChunk(m.agentRunID, m.agentCh)

	case agent.EventDone:
		m.agentRunning = false
		if m.agentCancel != nil {
			m.agentCancel()
			m.agentCancel = nil
		}

		reply := strings.TrimSpace(m.agentBuf.String())
		runErr := m.agentErr
		m.agentErr = nil
		if runErr != nil {
			if reply != "" {
				reply += "\n\n"
			}
			reply += fmt.Sprintf("> **Aviso:** execução finalizada com erro: `%v`", runErr)
			m.errMsg = runErr.Error()
		} else {
			m.errMsg = ""
			m.statusMsg = fmt.Sprintf("%s concluiu a resposta.", m.agentTarget)
		}
		if reply == "" {
			reply = "_(agente encerrou sem saída)_"
		}

		_ = m.sessions.AppendMessage(m.session, session.Message{
			Role:    session.RoleAgent,
			Agent:   m.agentTarget,
			Dir:     m.agentRunDir,
			Content: reply,
		})
		m.agentBuf.Reset()
		m.historyWidth = 0
		if m.viewDocPath == "" {
			m.refreshMainView(false)
		}

		// Verificação segura de troca de work_dir sugerida pelo agente.
		if suggested, ok := agent.DetectWorkDirSuggestion(reply); ok {
			isResearch := false
			if ac, found := m.cfg.FindAgent(m.agentTarget); found && ac.Role == config.RoleResearch {
				isResearch = true
			}
			cleanCur := filepath.Clean(m.session.Meta.WorkDir)
			cleanSug := filepath.Clean(suggested)
			if cleanSug != cleanCur && (isResearch || agent.NeedsWorkDirConfirm(cleanCur, cleanSug)) {
				m.pendingWorkDir = cleanSug
				m.mode = ModeConfirmDir
			}
		}
		return m, nil
	}
	return m, waitAgentChunk(m.agentRunID, m.agentCh)
}

func isAgyAgent(ac *config.AgentConfig) bool {
	if ac == nil {
		return false
	}
	if filepath.Base(strings.TrimSpace(ac.Command)) == "agy" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(ac.Name), "agy")
}

func (m *AppModel) handleReset() (tea.Model, tea.Cmd) {
	agentName := m.activeAgentName()
	ac := m.currentAgentConfig()

	// Para agentes agy (ou sem context_path próprio), rotaciona o session_id e arquiva
	// o JSONL anterior em vez de tocar em pastas globais como ~/.gemini.
	if isAgyAgent(ac) {
		oldID := m.session.Meta.ID
		archived, fresh, err := m.sessions.RotateSession(m.session)
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.session = fresh
		m.promptRevealed = false
		m.relayout()
		notice := fmt.Sprintf("Sessão `%s` rotacionada para `%s` (contexto limpo para `%s`).", oldID, fresh.Meta.ID, agentName)
		if archived != "" {
			notice += fmt.Sprintf(" Histórico anterior arquivado em `%s`.", shortenHome(archived))
		}
		_ = m.sessions.AppendMessage(m.session, session.Message{
			Role:    session.RoleSystem,
			Agent:   agentName,
			Dir:     m.activeDir(),
			Content: notice,
		})
		m.historyWidth = 0
		m.viewDocPath = ""
		m.autoScroll = true
		m.refreshMainView(true)
		m.statusMsg = fmt.Sprintf("Reset (%s): nova sessão %s (JSONL anterior arquivado).", agentName, fresh.Meta.ID)
		return m, nil
	}

	configured := ""
	if ac != nil {
		configured = ac.ContextPath
	}
	archived, target, err := m.sessions.ResetContext(m.session, agentName, configured)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}

	notice := fmt.Sprintf("Contexto local do agente `%s` limpo em `%s`.", agentName, shortenHome(target))
	if archived != "" {
		notice += fmt.Sprintf(" Cópia arquivada em `%s`.", shortenHome(archived))
	}
	_ = m.sessions.AppendMessage(m.session, session.Message{
		Role:    session.RoleSystem,
		Agent:   agentName,
		Dir:     m.activeDir(),
		Content: notice,
	})
	m.historyWidth = 0
	m.viewDocPath = ""
	m.refreshMainView(false)
	m.statusMsg = fmt.Sprintf("Contexto de %s resetado localmente.", agentName)
	return m, nil
}

func (m *AppModel) handleSessionCommand(cmd Command) (tea.Model, tea.Cmd) {
	switch cmd.SessionAction {
	case "new":
		s, err := m.sessions.NewNamed(cmd.SessionName, m.session.Meta.ResearchDir, m.session.Meta.WorkDir, m.activeAgentName())
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.session = s
		m.promptRevealed = false
		m.viewDocPath = ""
		m.historyWidth = 0
		m.autoScroll = true
		m.relayout()
		m.refreshMainView(true)
		if s.Meta.HasTitle() {
			m.statusMsg = fmt.Sprintf("Nova sessão criada: %q (%s)", s.Meta.DisplayTitle(), s.Meta.ID)
		} else {
			m.statusMsg = fmt.Sprintf("Nova sessão criada: %s", s.Meta.ID)
		}
		return m, nil

	case "load":
		return m.loadSessionByID(cmd.SessionID)

	case "title":
		if err := m.sessions.SetTitle(m.session, cmd.SessionTitle); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.historyWidth = 0
		m.refreshMainView(false)
		m.statusMsg = fmt.Sprintf("Título da sessão atualizado: %q", m.session.Meta.Title)
		return m, nil

	default: // "list"
		return m, m.openSessionPicker()
	}
}

func (m *AppModel) loadSessionByID(id string) (tea.Model, tea.Cmd) {
	s, err := m.sessions.Load(id)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.session = s
	m.promptRevealed = len(s.Messages) > 0
	if s.Meta.WorkDir != "" {
		if info, err := os.Stat(s.Meta.WorkDir); err == nil && info.IsDir() {
			_ = os.Chdir(s.Meta.WorkDir)
		}
		_ = m.dirHistory.Record(s.Meta.WorkDir)
		m.persistCwdFile()
	}
	m.viewDocPath = ""
	m.historyWidth = 0
	m.autoScroll = true
	m.relayout()
	m.refreshMainView(false)
	if s.Meta.HasTitle() {
		m.statusMsg = fmt.Sprintf("Sessão %q (%s) carregada (%d mensagens).", s.Meta.DisplayTitle(), s.Meta.ID, len(s.Messages))
	} else {
		m.statusMsg = fmt.Sprintf("Sessão %s carregada (%d mensagens).", s.Meta.ID, len(s.Messages))
	}
	return m, nil
}

// --- Renderização do viewport principal ---

func (m *AppModel) refreshMainView(resetTop bool) {
	if m.viewDocPath != "" {
		rendered := m.md.Render(m.viewDocRawMD)
		m.rawMainContent = rendered
		m.viewport.SetContent(rendered)
		if resetTop {
			m.viewport.GotoTop()
		}
		return
	}

	mdWidth := max(20, m.width-2)
	if m.historyWidth != mdWidth {
		m.md.SetWidth(mdWidth)
		m.renderedHistory = m.md.Render(m.buildConversationMarkdown())
		m.historyWidth = mdWidth
	}

	content := m.renderedHistory
	if m.agentRunning {
		content = m.appendStreamingBlock(content)
	}
	m.rawMainContent = content

	wasAtBottom := m.viewport.AtBottom()
	m.viewport.SetContent(content)
	if resetTop {
		m.viewport.GotoTop()
		m.autoScroll = m.viewport.AtBottom()
	} else if m.autoScroll || wasAtBottom {
		m.viewport.GotoBottom()
		m.autoScroll = true
	}
}

func (m *AppModel) updateStreamingViewport() {
	now := time.Now()
	raw := m.agentBuf.String()
	if raw != "" && (m.streamLastRender.IsZero() || now.Sub(m.streamLastRender) >= streamRenderInterval) {
		m.streamRendered = m.md.Render(raw)
		m.streamLastRender = now
	}
	content := m.appendStreamingBlock(m.renderedHistory)
	m.rawMainContent = content
	wasAtBottom := m.viewport.AtBottom()
	m.viewport.SetContent(content)
	if m.autoScroll || wasAtBottom {
		m.viewport.GotoBottom()
		m.autoScroll = true
	}
}

func (m *AppModel) appendStreamingBlock(base string) string {
	header := m.styles.StreamingBadge.Render(fmt.Sprintf(" %s %s ", m.spin.View(), m.agentTarget))
	streamText := m.streamRendered
	if streamText == "" {
		streamText = m.agentBuf.String()
	}
	if streamText == "" {
		streamText = "(aguardando saída do subagente...)"
	}
	if base == "" {
		return header + "\n\n" + streamText
	}
	return base + "\n\n" + header + "\n\n" + streamText
}

func (m *AppModel) buildConversationMarkdown() string {
	if m.session == nil || len(m.session.Messages) == 0 {
		return m.welcomeMarkdown()
	}
	var sb strings.Builder
	if m.session.Meta.HasTitle() {
		sb.WriteString(fmt.Sprintf("# %s\n\n", m.session.Meta.DisplayTitle()))
	}
	for i, msg := range m.session.Messages {
		if i > 0 {
			sb.WriteString("\n\n---\n\n")
		}
		ts := msg.Timestamp.Format("15:04:05")
		switch msg.EffectiveRole() {
		case session.RoleUser:
			sb.WriteString(fmt.Sprintf("### Você → `%s` (%s)\n\n%s", msg.Agent, ts, msg.Content))
		case session.RoleAgent:
			sb.WriteString(fmt.Sprintf("### Agente `%s` (%s)\n\n%s", msg.Agent, ts, msg.Content))
		default:
			sb.WriteString(fmt.Sprintf("> **Sistema (%s):** %s", ts, msg.Content))
		}
	}
	return sb.String()
}

func (m *AppModel) welcomeMarkdown() string {
	sessionDisplay := fmt.Sprintf("`%s`", m.session.Meta.ID)
	if m.session.Meta.HasTitle() {
		sessionDisplay = fmt.Sprintf("%s (`%s`)", m.session.Meta.DisplayTitle(), m.session.Meta.ID)
	}
	return fmt.Sprintf(`# marshell

Orquestrador TUI de subagentes com separação explícita de diretórios:

- **Sessão:** %s
- **Dir X (Pesquisa):** `+"`%s`"+`
- **Dir Y (Trabalho):** `+"`%s`"+`
- **Agente ativo:** `+"`%s`"+`

## Atalhos (NORMAL)
- `+"`j` / `k`"+` — rolar linha
- `+"`Ctrl+d` / `Ctrl+u`"+` — meia página
- `+"`Ctrl+f` / `Ctrl+b`"+` ou `+"`PgDn` / `PgUp`"+` — página inteira
- `+"`g` / `G`"+` — início / fim
- `+"`/`"+` — buscar no buffer (`+"`n` / `N`"+` próxima/anterior)
- `+"`i`"+` — entrar em `+"`INSERT`"+` (enviar prompt)
- `+"`:`"+` — entrar em `+"`COMMAND`"+`
- `+"`Ctrl+p`"+` — picker fuzzy Telescope (`+"`:dir`"+`)
- `+"`Esc`"+` — fechar overlay / voltar para a conversa

## Comandos determinísticos
- `+"`:! <cmd>`"+` — executa comando shell no diretório ativo (overlay paginado em texto puro)
- `+"`:dir [caminho]`"+` — troca `+"`work_dir`"+` (sem argumento abre picker Telescope)
- `+"`:agent [nome]`"+` — alterna o agente ativo (sem argumento abre picker fuzzy)
- `+"`:dispatch <agente> [arquivo.md]`"+` — envia um plano `+"`.md`"+` do Dir X para um subagente no Dir Y
- `+"`:view [arquivo.md]`"+` — visualiza um `+"`.md`"+` de pesquisa no pager
- `+"`:reset`"+` — limpa/arquiva o contexto local sem chamar LLM
- `+"`:session [new|list|load <id>|title <título>]`"+` — gerencia sessões persistidas em JSONL
- `+"`:q` / `:quit`"+` — encerra com limpeza de processos filhos
`, sessionDisplay, m.session.Meta.ResearchDir, m.session.Meta.WorkDir, m.activeAgentName())
}

// --- View ---

func (m *AppModel) View() string {
	if !m.ready {
		return "Inicializando marshell..."
	}

	statusLine := m.renderStatusLine()
	bottomBar := m.renderBottomBar()

	if m.overlay == OverlayShell {
		hdrText := fmt.Sprintf(":! %s   [%s]   %s   (Esc fecha)", m.shellCmd, shortenHome(m.shellDir), m.shellExitInfo)
		hdr := m.styles.OverlayHeader.Width(m.width).MaxHeight(1).Render(truncateRunes(hdrText, max(10, m.width-2)))
		return lipgloss.JoinVertical(lipgloss.Left, hdr, m.shellView.View(), statusLine, bottomBar)
	}

	if m.isPickerOverlay() {
		pickerView := m.picker.View(m.width, max(8, m.height-2), m.styles)
		centered := lipgloss.Place(m.width, max(3, m.height-2), lipgloss.Center, lipgloss.Center, pickerView)
		return lipgloss.JoinVertical(lipgloss.Left, centered, statusLine, bottomBar)
	}

	if !m.showPromptBox() {
		return lipgloss.JoinVertical(lipgloss.Left, m.viewport.View(), statusLine, bottomBar)
	}

	promptStyle := m.styles.PromptBox
	if m.mode == ModeInsert {
		promptStyle = m.styles.PromptBoxFocus
	}
	promptBox := promptStyle.Width(max(10, m.width-2)).Render(m.promptIn.View())

	return lipgloss.JoinVertical(lipgloss.Left, m.viewport.View(), promptBox, statusLine, bottomBar)
}

func (m *AppModel) renderStatusLine() string {
	var modeStyle lipgloss.Style
	switch m.mode {
	case ModeInsert:
		modeStyle = m.styles.ModeInsert
	case ModeCommand:
		modeStyle = m.styles.ModeCommand
	case ModeSearch:
		modeStyle = m.styles.ModeSearch
	case ModeConfirmDir:
		modeStyle = m.styles.ModeConfirm
	default:
		modeStyle = m.styles.ModeNormal
	}
	modeBadge := modeStyle.Render("[" + m.mode.String() + "]")

	agentStyle := m.styles.AgentCode
	roleName := config.RoleCode
	if a := m.currentAgentConfig(); a != nil {
		roleName = a.Role
		if a.Role == config.RoleResearch {
			agentStyle = m.styles.AgentResearch
		}
	}
	agentLabel := fmt.Sprintf("%s (%s)", m.activeAgentName(), roleName)
	if m.overlay == OverlayShell {
		agentLabel = "shell (:!)"
	}
	agentBadge := agentStyle.Render(agentLabel)

	sep := m.styles.Dim.Render(" | ")

	activeVP := m.viewport
	if m.overlay == OverlayShell {
		activeVP = m.shellView
	}
	pageBadge := m.styles.PageBadge.Render(FormatPage(ViewportPage(activeVP)))
	right := lipgloss.JoinHorizontal(lipgloss.Center, sep, pageBadge)

	// Calcula o orçamento disponível para dirBadge (preservando espaço para streaming e título da sessão).
	var extraLeft string
	if m.agentRunning {
		extraLeft = lipgloss.JoinHorizontal(lipgloss.Center, sep, m.styles.StreamingBadge.Render(m.spin.View()+" stream"))
	} else if m.shellRunning {
		extraLeft = lipgloss.JoinHorizontal(lipgloss.Center, sep, m.styles.StreamingBadge.Render(m.spin.View()+" :!"))
	}
	baseLeft := lipgloss.JoinHorizontal(lipgloss.Center, modeBadge, sep, agentBadge)
	hasTitle := m.overlay != OverlayShell && m.session != nil && m.session.Meta.HasTitle()
	reservedTitle := 0
	if hasTitle {
		reservedTitle = 32
	}
	// Desconta separador + padding do dirBadge (3 + 2 = 5).
	dirBudget := m.width - lipgloss.Width(baseLeft) - lipgloss.Width(extraLeft) - lipgloss.Width(right) - reservedTitle - 5

	dirDisplay := m.formatStatusDir(dirBudget)
	dirBadge := m.styles.DirBadge.Render(dirDisplay)

	left := lipgloss.JoinHorizontal(lipgloss.Center, baseLeft, sep, dirBadge)
	if extraLeft != "" {
		left = lipgloss.JoinHorizontal(lipgloss.Center, left, extraLeft)
	}

	avail := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if hasTitle && avail >= 16 {
		maxTitle := min(40, avail-6)
		titleBadge := m.styles.SessionBadge.Render(truncateRunes(m.session.Meta.DisplayTitle(), maxTitle))
		left = lipgloss.JoinHorizontal(lipgloss.Center, left, sep, titleBadge)
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right)
	if gap < 0 {
		gap = 0
	}
	spacer := m.styles.StatusBar.Render(strings.Repeat(" ", gap))
	return m.styles.StatusBar.Width(m.width).MaxHeight(1).Render(left + spacer + right)
}

func (m *AppModel) formatStatusDir(budget int) string {
	if m.overlay == OverlayShell {
		return compactPath(m.shellDir, budget)
	}
	if a := m.currentAgentConfig(); a != nil && a.Role == config.RoleResearch &&
		m.session != nil && m.session.Meta.WorkDir != "" &&
		filepath.Clean(m.session.Meta.WorkDir) != filepath.Clean(m.session.Meta.ResearchDir) {
		rDisp := shortenHome(m.session.Meta.ResearchDir)
		wDisp := shortenHome(m.session.Meta.WorkDir)
		full := fmt.Sprintf("%s | Y:%s", rDisp, wDisp)
		if budget <= 0 || len([]rune(full)) <= budget {
			return full
		}
		// Compacta preservando o final dos caminhos quando a largura é limitada.
		half := max(10, (budget-5)/2)
		return fmt.Sprintf("%s | Y:%s", compactPath(m.session.Meta.ResearchDir, half), compactPath(m.session.Meta.WorkDir, half))
	}
	return compactPath(m.activeDir(), budget)
}

func compactPath(p string, maxLen int) string {
	s := shortenHome(p)
	r := []rune(s)
	if maxLen <= 0 || len(r) <= maxLen {
		return s
	}
	if maxLen <= 2 {
		return "…"
	}
	tail := string(r[len(r)-(maxLen-1):])
	if idx := strings.IndexRune(tail, filepath.Separator); idx > 0 && idx < len(tail)-1 {
		return "…" + tail[idx:]
	}
	return "…" + tail
}

func (m *AppModel) renderBottomBar() string {
	maxText := max(10, m.width-2)
	if m.mode == ModeConfirmDir {
		prompt := fmt.Sprintf("Mudar work_dir para %s? [y/n]", m.pendingWorkDir)
		return m.styles.ConfirmBar.Width(m.width).MaxHeight(1).Render(truncateRunes(prompt, maxText))
	}
	if m.mode == ModeCommand || m.mode == ModeSearch {
		return m.styles.CommandBar.Width(m.width).MaxHeight(1).Render(m.cmdIn.View())
	}
	if m.errMsg != "" {
		return m.styles.StatusError.Width(m.width).MaxHeight(1).Render(truncateRunes("ERRO: "+m.errMsg, m.width))
	}
	return m.styles.StatusInfo.Width(m.width).MaxHeight(1).Render(truncateRunes(m.statusMsg, m.width))
}

func truncateRunes(s string, maxLen int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if maxLen <= 0 || len(r) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return "…"
	}
	return string(r[:maxLen-1]) + "…"
}

func shortenHome(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(os.PathSeparator)) {
		return "~" + p[len(home):]
	}
	return p
}

func collectMarkdownFiles(root string, skipInstructionFiles bool) []string {
	if root == "" {
		return nil
	}
	var files []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "archive") {
				return filepath.SkipDir
			}
			return nil
		}
		if skipInstructionFiles && strings.EqualFold(d.Name(), "GEMINI.md") {
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			files = append(files, path)
		}
		return nil
	})
	sort.Strings(files)
	return files
}
