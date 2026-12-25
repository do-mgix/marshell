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
	"marshell/internal/renderer"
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
	ModeConfirmAgentSwitch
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
	case ModeConfirmDir, ModeConfirmAgentSwitch:
		return "CONFIRM"
	default:
		return "NORMAL"
	}
}

type InputTarget int

const (
	TargetCmd InputTarget = iota
	TargetAgent
)

func (t InputTarget) String() string {
	switch t {
	case TargetAgent:
		return "AGENT"
	default:
		return "CMD"
	}
}

type OverlayKind int

const (
	OverlayNone OverlayKind = iota
	OverlayDirPicker
	OverlayAgentPicker
	OverlayDispatchPicker
	OverlayViewPicker
	OverlayVistaPicker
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

type persistentAgentEventMsg struct {
	runID int
	event agent.PersistentEvent
}

type interactiveDoneMsg struct {
	agentName string
	dir       string
	duration  time.Duration
	err       error
}

type vistaPlayDoneMsg struct {
	label string
	err   error
}

type vistaResizeDebounceMsg struct {
	seq int
}

type vistaTypewriterTickMsg time.Time

const (
	streamRenderInterval        = 150 * time.Millisecond
	shellVistaRenderInterval    = 300 * time.Millisecond
	vistaResizeDebounceInterval = 180 * time.Millisecond
	vistaTypewriterFPS          = 30
	vistaTypewriterDefaultSpeed = 180.0 // chars visíveis por segundo no viewport inline
)

type AppModel struct {
	cfg        *config.Config
	styles     Styles
	sessions   *session.Manager
	session    *session.Session
	dirHistory *session.DirHistory
	runners    map[string]agent.AgentRunner
	shellExec  *shell.Executor

	mode        Mode
	inputTarget InputTarget
	overlay     OverlayKind

	// Sub-páginas (abas): 1/1 - [cmd], chat, doc ou vazio
	tabs      []*Tab
	activeTab int
	nextTabID int

	promptIn textarea.Model
	cmdIn    textinput.Model
	picker   PickerModel
	spin     spinner.Model
	md       *MarkdownRenderer
	vista                 *renderer.VistaRenderer
	vistaActiveLastRender bool
	vistaLastErr          string

	// Animação typewriter inline sobre frames já renderizados pelo vista --static
	twActive     bool
	twTabID      int
	twFullText   string
	twBaseReveal int
	twTotal      int
	twStart      time.Time
	twSpeed      float64

	width     int
	height    int
	ready     bool
	resizeSeq int

	// Cache de renderização do histórico da conversa (TabChat)
	renderedHistory string
	historyWidth    int
	historyHeight   int
	shellRunID      int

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

	// Estado auxiliar para pickers, integração de cwd, visibilidade do prompt e confirmações
	pendingDispatchAgent string
	pendingWorkDir       string
	pendingSwitchFrom    string
	pendingSwitchAgent   string
	pendingSwitchModel   string
	pendingSwitchChoice  int // 0 = OK, 1 = SHARE CONTEXT
	pendingSharedContext string
	cwdFile              string

	// Histórico compartilhado do terminal para :!cmd e INSERT - CMD
	shellHistPath      string
	shellHistCache     []string
	shellHistMatches   []string
	shellHistIdx       int
	shellHistDraft     string
	promptHistMatches  []string
	promptHistIdx      int
	promptHistDraft    string

	// Busca no buffer ativo (Ctrl+f + n/N)
	searchQuery string
	searchLines []int
	searchIdx   int

	// Autocompletion ao vivo no modo `/` (ModeCommand)
	cmdCompletions  []CompletionItem
	cmdCompIdx      int
	cmdCompSelected bool

	// Descoberta em cache de modelos disponíveis (aichat --list-models / agy models)
	modelDiscoverer  func(ctx context.Context, command string) ([]agent.ModelOption, error)
	discoveredModels map[string][]agent.ModelOption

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
	ta.Placeholder = promptPlaceholderFor(TargetCmd)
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
	ci.Prompt = "/"
	ci.Blur()

	sp := spinner.New()
	sp.Spinner = spinner.MiniDot

	initialTab := newEmptyTab(1, 80, 20)
	m := &AppModel{
		cfg:           cfg,
		styles:        DefaultStyles(),
		sessions:      mgr,
		session:       sess,
		dirHistory:    dirHistory,
		runners:       runners,
		shellExec:     shell.NewExecutor(),
		mode:          ModeNormal,
		inputTarget:   TargetCmd,
		overlay:       OverlayNone,
		tabs:          []*Tab{initialTab},
		activeTab:     0,
		nextTabID:     1,
		promptIn:      ta,
		cmdIn:         ci,
		picker:        NewPickerModel(),
		spin:             sp,
		md:               NewMarkdownRenderer(78),
		vista:            renderer.NewVistaRenderer(cfg.Vista),
		twSpeed:          vistaTypewriterDefaultSpeed,
		shellHistPath:    shell.ResolveHistoryPath(),
		shellHistIdx:     -1,
		promptHistIdx:    -1,
		modelDiscoverer:  agent.DiscoverModels,
		discoveredModels: make(map[string][]agent.ModelOption),
		statusMsg:        "i=INSERT | Alt+w=CMD/AGENT | /=comandos | /?=ajuda | Ctrl+f=buscar | Ctrl+p=/dir | Ctrl+a=/agent | Ctrl+s=/session | Alt+1..9 | Ctrl+t/w",
	}
	return m, nil
}

// Cleanup cancela quaisquer processos filhos ativos (subagentes ou :!cmd em qualquer sub-página)
// e aguarda brevemente o encerramento do process group para evitar processos órfãos ao sair.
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
	for _, tab := range m.tabs {
		if tab.AgentProc != nil {
			tab.AgentProc.Close()
			tab.AgentProc = nil
			tab.AgentProcRunID = 0
			tab.AgentBusy = false
		}
		if tab.ShellCancel != nil {
			tab.ShellCancel()
			tab.ShellCancel = nil
			if tab.ShellCh != nil {
				waitDrain(tab.ShellCh, 700*time.Millisecond)
			}
			tab.ShellRunning = false
		}
	}
	m.agentRunning = false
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

// SetShellHistoryPath define um caminho customizado para o arquivo de histórico de :!cmd e INSERT - CMD.
func (m *AppModel) SetShellHistoryPath(path string) {
	m.shellHistPath = strings.TrimSpace(path)
	m.shellHistCache = nil
	m.resetShellHistoryNav()
	m.resetPromptShellHistoryNav()
}

// SetModelDiscoverer permite injetar a descoberta de modelos (ex: nos testes unitários).
func (m *AppModel) SetModelDiscoverer(fn func(ctx context.Context, command string) ([]agent.ModelOption, error)) {
	m.modelDiscoverer = fn
	m.discoveredModels = make(map[string][]agent.ModelOption)
}

func (m *AppModel) activeAgentModel() string {
	if m.session != nil && strings.TrimSpace(m.session.Meta.ActiveModel) != "" {
		return m.session.Meta.ActiveModel
	}
	if a := m.currentAgentConfig(); a != nil {
		return a.Model
	}
	return ""
}

func promptPlaceholderFor(t InputTarget) string {
	if t == TargetAgent {
		return "Digite um prompt para o agente... (Alt+w muda para CMD | Esc NORMAL)"
	}
	return "Digite um comando shell... (↑/↓ histórico | Alt+w muda para AGENT | Esc NORMAL)"
}

func (m *AppModel) toggleInputTarget() {
	if m.inputTarget == TargetCmd {
		m.inputTarget = TargetAgent
		m.statusMsg = "Modo AGENT ativo (Alt+w alterna para CMD)."
	} else {
		m.inputTarget = TargetCmd
		m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		m.statusMsg = "Modo CMD ativo (Alt+w alterna para AGENT)."
	}
	m.promptIn.Placeholder = promptPlaceholderFor(m.inputTarget)
	m.resetPromptShellHistoryNav()
}

func (m *AppModel) showPromptBox() bool {
	return m.mode == ModeInsert
}

func (m *AppModel) currentTab() *Tab {
	if len(m.tabs) == 0 {
		m.nextTabID++
		m.tabs = []*Tab{newEmptyTab(m.nextTabID, max(80, m.width), max(3, m.height-2))}
		m.activeTab = 0
	}
	if m.activeTab < 0 {
		m.activeTab = 0
	}
	if m.activeTab >= len(m.tabs) {
		m.activeTab = len(m.tabs) - 1
	}
	return m.tabs[m.activeTab]
}

func (m *AppModel) anyShellRunning() bool {
	for _, tab := range m.tabs {
		if tab.ShellRunning {
			return true
		}
	}
	return false
}

func (m *AppModel) findShellTabByRunID(runID int) (*Tab, int) {
	for i, tab := range m.tabs {
		if tab.Kind == TabShell && tab.ShellRunID == runID {
			return tab, i
		}
	}
	return nil, -1
}

func (m *AppModel) findChatTab() (*Tab, int) {
	for i, tab := range m.tabs {
		if tab.Kind == TabChat {
			return tab, i
		}
	}
	return nil, -1
}

func (m *AppModel) findPersistentAgentTab(runID int) (*Tab, int) {
	for i, tab := range m.tabs {
		if tab.AgentProc != nil && tab.AgentProcRunID == runID {
			return tab, i
		}
	}
	return nil, -1
}

func (m *AppModel) closeTabAgentProc(tab *Tab) {
	if tab == nil || tab.AgentProc == nil {
		return
	}
	wasBusy := tab.AgentBusy
	tab.AgentProc.Close()
	tab.AgentProc = nil
	tab.AgentProcRunID = 0
	tab.AgentConversationID = ""
	tab.AgentBusy = false
	if wasBusy && m.agentCancel == nil {
		m.agentRunning = false
	}
}

func (m *AppModel) closeAllAgentProcs() {
	for _, tab := range m.tabs {
		m.closeTabAgentProc(tab)
	}
}

func (m *AppModel) ensureChatTab() *Tab {
	if tab, idx := m.findChatTab(); tab != nil {
		m.activeTab = idx
		return tab
	}
	cur := m.currentTab()
	if cur.Kind == TabEmpty {
		cur.Kind = TabChat
		cur.Title = "chat"
		cur.AutoScroll = true
		return cur
	}
	m.nextTabID++
	tab := newEmptyTab(m.nextTabID, max(10, m.width), m.viewportHeightFor(&Tab{Kind: TabChat}))
	tab.Kind = TabChat
	tab.Title = "chat"
	m.tabs = append(m.tabs, tab)
	m.activeTab = len(m.tabs) - 1
	return tab
}

func (m *AppModel) openDocTab(path, title, rawMD string) *Tab {
	for i, tab := range m.tabs {
		if tab.Kind == TabDoc && tab.DocPath == path {
			tab.Title = title
			tab.DocRawMD = rawMD
			m.activeTab = i
			m.renderDocTab(tab, true)
			return tab
		}
	}
	var tab *Tab
	cur := m.currentTab()
	if cur.Kind == TabEmpty {
		tab = cur
	} else {
		m.nextTabID++
		tab = newEmptyTab(m.nextTabID, max(10, m.width), m.viewportHeightFor(&Tab{Kind: TabDoc}))
		m.tabs = append(m.tabs, tab)
		m.activeTab = len(m.tabs) - 1
	}
	tab.Kind = TabDoc
	tab.Title = title
	tab.DocPath = path
	tab.DocRawMD = rawMD
	tab.AutoScroll = false
	m.relayout()
	m.renderDocTab(tab, true)
	return tab
}

func (m *AppModel) renderDocTab(tab *Tab, resetTop bool) bool {
	if tab == nil || tab.Kind != TabDoc {
		return false
	}
	if resetTop {
		tab.VistaPageIdx = 0
		tab.VistaRenderedPage = -1
		tab.VistaRenderedSrc = ""
	}
	renderWidth := max(20, m.width)
	renderHeight := max(3, tab.Viewport.Height)
	if m.vista != nil && m.vista.Enabled() && strings.TrimSpace(tab.DocRawMD) != "" {
		pages := renderer.PaginateMarkdownBuffer(tab.DocRawMD, renderWidth, renderHeight, m.vista.StaticArgs())
		if len(pages) > 0 {
			usedVista, didRender := m.syncVistaLazyBuffer(tab, pages, true)
			if usedVista {
				return didRender
			}
		}
	}

	tab.clearVistaLazy()
	m.vistaActiveLastRender = false
	savedOffset := tab.Viewport.YOffset
	m.md.SetWidth(max(20, renderWidth-2))
	rendered := m.md.Render(tab.DocRawMD)
	tab.RawContent = rendered
	tab.Viewport.SetContent(rendered)
	if resetTop {
		tab.Viewport.GotoTop()
	} else {
		tab.Viewport.SetYOffset(savedOffset)
	}
	return false
}

func (m *AppModel) openEmptyTab() {
	m.nextTabID++
	tab := newEmptyTab(m.nextTabID, max(10, m.width), m.viewportHeightFor(&Tab{Kind: TabEmpty}))
	m.tabs = append(m.tabs, tab)
	m.activeTab = len(m.tabs) - 1
	m.relayout()
	m.statusMsg = fmt.Sprintf("Nova sub-página %s aberta.", formatTabBadge(m.activeTab, len(m.tabs), tab, ""))
}

func (m *AppModel) closeCurrentTab() {
	tab := m.currentTab()
	if tab.AgentProc != nil {
		m.closeTabAgentProc(tab)
	}
	if tab.ShellCancel != nil {
		tab.ShellCancel()
		tab.ShellCancel = nil
		if tab.ShellCh != nil {
			waitDrain(tab.ShellCh, 300*time.Millisecond)
		}
		tab.ShellRunning = false
	}
	if len(m.tabs) <= 1 {
		m.nextTabID++
		m.tabs[0] = newEmptyTab(m.nextTabID, max(10, m.width), m.viewportHeightFor(&Tab{Kind: TabEmpty}))
		m.activeTab = 0
		m.relayout()
		m.statusMsg = "Sub-página fechada."
		return
	}
	m.tabs = append(m.tabs[:m.activeTab], m.tabs[m.activeTab+1:]...)
	if m.activeTab >= len(m.tabs) {
		m.activeTab = len(m.tabs) - 1
	}
	m.relayout()
	cur := m.currentTab()
	m.statusMsg = fmt.Sprintf("Sub-página fechada → %s", formatTabBadge(m.activeTab, len(m.tabs), cur, ""))
}

func (m *AppModel) selectTab(num int) {
	idx := num - 1
	if idx < 0 || idx >= len(m.tabs) {
		m.statusMsg = fmt.Sprintf("Sub-página %d não existe (%d aberta(s)).", num, len(m.tabs))
		return
	}
	m.activeTab = idx
	cur := m.currentTab()
	if cur.Kind == TabChat {
		m.refreshChatTab(false)
	}
	m.relayout()
	m.statusMsg = fmt.Sprintf("Sub-página %s", formatTabBadge(m.activeTab, len(m.tabs), cur, ""))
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
		wasReady := m.ready
		sizeChanged := m.width != msg.Width || m.height != msg.Height
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		if wasReady && sizeChanged && m.vista != nil && m.vista.Enabled() {
			m.resizeLayoutOnly()
			m.resizeSeq++
			seq := m.resizeSeq
			return m, tea.Tick(vistaResizeDebounceInterval, func(time.Time) tea.Msg {
				return vistaResizeDebounceMsg{seq: seq}
			})
		}
		m.relayout()
		return m, nil

	case vistaResizeDebounceMsg:
		if msg.seq != m.resizeSeq {
			return m, nil
		}
		m.finishTypewriter()
		m.relayout()
		return m, nil

	case vistaTypewriterTickMsg:
		return m, m.handleTypewriterTick(time.Time(msg))

	case vistaPlayDoneMsg:
		if msg.err != nil {
			m.errMsg = fmt.Sprintf("vista --play falhou: %v", msg.err)
		} else {
			m.errMsg = ""
			m.statusMsg = fmt.Sprintf("Retornou do vista (%s).", msg.label)
		}
		return m, nil

	case shellChunkMsg:
		return m.handleShellChunk(msg)

	case agentChunkMsg:
		return m.handleAgentChunk(msg)

	case persistentAgentEventMsg:
		return m.handlePersistentAgentEvent(msg)

	case interactiveDoneMsg:
		return m.handleInteractiveDone(msg)

	case spinner.TickMsg:
		if m.agentRunning || m.anyShellRunning() {
			var cmd tea.Cmd
			m.spin, cmd = m.spin.Update(msg)
			return m, cmd
		}
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m.handleCtrlC()
		}

		// Prompts explícitos de confirmação têm prioridade.
		if m.mode == ModeConfirmDir {
			return m.updateConfirmDir(msg)
		}
		if m.mode == ModeConfirmAgentSwitch {
			return m.updateConfirmAgentSwitch(msg)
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

	default:
		if !m.isPickerOverlay() && (m.mode == ModeNormal || m.mode == ModeInsert) && isCSIToggleTargetMsg(msg) {
			m.toggleInputTarget()
			return m, nil
		}
	}

	return m, nil
}

func (m *AppModel) isPickerOverlay() bool {
	switch m.overlay {
	case OverlayDirPicker, OverlayAgentPicker, OverlayDispatchPicker, OverlayViewPicker, OverlayVistaPicker, OverlaySessionPicker:
		return true
	default:
		return false
	}
}

func (m *AppModel) handleCtrlC() (tea.Model, tea.Cmd) {
	cur := m.currentTab()
	if cur.Kind == TabShell && cur.ShellRunning && cur.ShellCancel != nil {
		cur.ShellCancel()
		cur.ShellCancel = nil
		cur.ShellRunning = false
		cur.ShellExitInfo = "cancelado"
		m.statusMsg = fmt.Sprintf("Comando :! %s cancelado via Ctrl+c.", cur.ShellCmd)
		return m, nil
	}
	if m.agentRunning && m.agentCancel != nil {
		m.agentCancel()
		m.agentCancel = nil
		m.statusMsg = fmt.Sprintf("Cancelando execução de %s...", m.agentTarget)
		return m, nil
	}
	if m.agentRunning {
		for _, tab := range m.tabs {
			if tab.AgentProc != nil && tab.AgentBusy {
				name := tab.AgentProcName
				m.closeTabAgentProc(tab)
				m.statusMsg = fmt.Sprintf("Pesquisa %s cancelada via Ctrl+c (próximo prompt abre nova conversa).", name)
				return m, nil
			}
		}
	}
	m.Cleanup()
	return m, tea.Quit
}

func (m *AppModel) completionBoxHeight() int {
	if m.mode != ModeCommand || len(m.cmdCompletions) == 0 {
		return 0
	}
	return min(6, len(m.cmdCompletions))
}

func (m *AppModel) viewportHeightFor(tab *Tab) int {
	// Base: 1 statusline + 1 bottomBar
	reserved := 2 + m.completionBoxHeight()
	if m.showPromptBox() {
		reserved += 5
	}
	if tab != nil && tab.hasHeader() {
		reserved += 1
	}
	if m.height <= 0 {
		return 20
	}
	return max(3, m.height-reserved)
}

func (m *AppModel) resizeLayoutOnly() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	for _, tab := range m.tabs {
		tab.Viewport.Width = m.width
		tab.Viewport.Height = m.viewportHeightFor(tab)
	}
	m.promptIn.SetWidth(max(10, m.width-4))
	m.cmdIn.Width = max(10, m.width-4)
}

func (m *AppModel) relayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}

	m.resizeLayoutOnly()

	renderWidth := max(20, m.width)
	renderHeight := max(3, m.height)
	if m.historyWidth != renderWidth || m.historyHeight != renderHeight {
		m.md.SetWidth(max(20, m.width-2))
		m.historyWidth = 0 // força re-render do cache na nova geometria
		m.historyHeight = renderHeight
		m.refreshChatTab(false)
		for _, tab := range m.tabs {
			switch tab.Kind {
			case TabDoc:
				m.renderDocTab(tab, false)
			case TabShell:
				if tab.ShellBuf.Len() > 0 {
					m.renderShellTab(tab, true, true)
				}
			}
		}
	}
}

func (m *AppModel) activeViewport() *viewport.Model {
	return &m.currentTab().Viewport
}

func (m *AppModel) activeSearchContent() string {
	tab := m.currentTab()
	if m.vista != nil && m.vista.Enabled() {
		switch tab.Kind {
		case TabShell:
			if tab.ShellBuf.Len() > 0 {
				return tab.ShellBuf.String()
			}
		case TabDoc:
			if tab.DocRawMD != "" {
				return tab.DocRawMD
			}
		case TabChat:
			if raw := m.buildConversationMarkdown(); raw != "" {
				return raw
			}
		}
	}
	return tab.RawContent
}

func (m *AppModel) syncActiveAutoScroll() {
	tab := m.currentTab()
	tab.AutoScroll = tab.Viewport.AtBottom()
}

func (m *AppModel) updateNormal(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	tab := m.currentTab()
	vp := &tab.Viewport

	switch msg.String() {
	case "down":
		if !tab.VistaLazyActive {
			vp.LineDown(1)
			m.syncActiveAutoScroll()
		}
	case "k", "up":
		if !tab.VistaLazyActive {
			vp.LineUp(1)
			m.syncActiveAutoScroll()
		}
	case "left", "j", "ctrl+b", "pgup":
		return m, m.turnPage(-1)
	case "right", "l", "pgdown":
		return m, m.turnPage(1)
	case "ctrl+d":
		if !tab.VistaLazyActive {
			vp.HalfPageDown()
			m.syncActiveAutoScroll()
		}
	case "ctrl+u":
		if !tab.VistaLazyActive {
			vp.HalfPageUp()
			m.syncActiveAutoScroll()
		}
	case "g":
		if tab.VistaLazyActive {
			return m, m.jumpToVistaPage(tab, 0)
		}
		vp.GotoTop()
		m.syncActiveAutoScroll()
	case "G":
		if tab.VistaLazyActive && len(tab.VistaPages) > 0 {
			return m, m.jumpToVistaPage(tab, len(tab.VistaPages)-1)
		}
		vp.GotoBottom()
		m.syncActiveAutoScroll()
	case "n":
		m.jumpSearch(1)
	case "N":
		m.jumpSearch(-1)
	case "ctrl+f":
		m.mode = ModeSearch
		m.errMsg = ""
		m.cmdIn.Prompt = "buscar: "
		m.cmdIn.SetValue("")
		m.cmdIn.Focus()
		return m, textinput.Blink
	case "i":
		m.mode = ModeInsert
		m.errMsg = ""
		if m.inputTarget == TargetCmd {
			m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		}
		m.resetPromptShellHistoryNav()
		m.promptIn.Placeholder = promptPlaceholderFor(m.inputTarget)
		m.relayout()
		m.promptIn.Focus()
		return m, textarea.Blink
	case " ":
		if m.twActive {
			m.finishTypewriter()
			return m, nil
		}
	case "esc":
		m.errMsg = ""
		if m.twActive {
			m.finishTypewriter()
		}
	case "/", ":":
		m.mode = ModeCommand
		m.errMsg = ""
		m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		m.resetShellHistoryNav()
		m.cmdIn.Prompt = "/"
		m.cmdIn.SetValue("")
		m.cmdIn.Focus()
		m.refreshCommandCompletions()
		return m, textinput.Blink
	case "ctrl+a":
		return m, m.openAgentPicker()
	case "ctrl+p":
		return m, m.openDirPicker()
	case "ctrl+s":
		return m, m.openSessionPicker()
	case "ctrl+t":
		m.openEmptyTab()
		return m, nil
	case "ctrl+w":
		m.finishTypewriter()
		m.closeCurrentTab()
		return m, nil
	default:
		if isToggleTargetKey(msg) {
			m.toggleInputTarget()
			return m, nil
		}
		if num, ok := parseAltDigitKey(msg.String()); ok {
			m.selectTab(num)
			return m, nil
		}
	}
	return m, nil
}

func (m *AppModel) updateInsert(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if isToggleTargetKey(msg) {
		m.toggleInputTarget()
		return m, nil
	}

	if msg.String() == "esc" {
		m.mode = ModeNormal
		m.promptIn.Blur()
		m.resetPromptShellHistoryNav()
		m.relayout()
		return m, nil
	}

	if m.inputTarget == TargetCmd && !strings.Contains(m.promptIn.Value(), "\n") {
		switch msg.String() {
		case "up":
			m.navigatePromptShellHistory(-1)
			return m, nil
		case "down":
			if m.promptHistIdx >= 0 {
				m.navigatePromptShellHistory(1)
				return m, nil
			}
		}
	}

	if m.isSubmitKey(msg) {
		text := strings.TrimSpace(m.promptIn.Value())
		if text == "" {
			return m, nil
		}
		m.promptIn.Reset()
		m.resetPromptShellHistoryNav()
		m.mode = ModeNormal
		m.promptIn.Blur()
		m.relayout()
		if m.inputTarget == TargetCmd {
			return m.executeShellInput(text)
		}
		return m.startAgentPrompt(m.activeAgentName(), text, "")
	}

	if m.cfg.SubmitKey == "enter" && msg.String() == "alt+enter" {
		m.resetPromptShellHistoryNav()
		m.promptIn.InsertString("\n")
		return m, nil
	}

	prev := m.promptIn.Value()
	var cmd tea.Cmd
	m.promptIn, cmd = m.promptIn.Update(msg)
	if m.promptIn.Value() != prev {
		m.resetPromptShellHistoryNav()
	}
	return m, cmd
}

func (m *AppModel) resetPromptShellHistoryNav() {
	m.promptHistIdx = -1
	m.promptHistDraft = ""
	m.promptHistMatches = nil
}

func (m *AppModel) navigatePromptShellHistory(delta int) {
	if m.promptHistIdx == -1 {
		if delta >= 0 {
			return
		}
		if len(m.shellHistCache) == 0 {
			m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		}
		m.promptHistDraft = m.promptIn.Value()
		prefix := strings.TrimSpace(m.promptHistDraft)
		var matches []string
		for _, entry := range m.shellHistCache {
			if prefix == "" || strings.HasPrefix(entry, prefix) {
				matches = append(matches, entry)
			}
		}
		if len(matches) == 0 {
			return
		}
		m.promptHistMatches = matches
		m.promptHistIdx = len(matches) - 1
		m.promptIn.SetValue(matches[m.promptHistIdx])
		m.promptIn.CursorEnd()
		return
	}

	next := m.promptHistIdx + delta
	if next < 0 {
		next = 0
	}
	if next >= len(m.promptHistMatches) {
		draft := m.promptHistDraft
		m.resetPromptShellHistoryNav()
		m.promptIn.SetValue(draft)
		m.promptIn.CursorEnd()
		return
	}
	m.promptHistIdx = next
	m.promptIn.SetValue(m.promptHistMatches[m.promptHistIdx])
	m.promptIn.CursorEnd()
}

// executeShellInput executa um comando digitado diretamente em INSERT - CMD.
// Comandos `cd` simples atualizam work_dir e o diretório real do processo diretamente.
func (m *AppModel) executeShellInput(command string) (tea.Model, tea.Cmd) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return m, nil
	}
	if target, isSimpleCD, err := parseSimpleCDCommand(trimmed, m.session.Meta.WorkDir); isSimpleCD {
		_ = shell.AppendHistory(m.shellHistPath, trimmed)
		m.shellHistCache, _ = shell.LoadHistory(m.shellHistPath)
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		if err := m.applyWorkDir(target); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.errMsg = ""
		m.statusMsg = fmt.Sprintf("work_dir alterado para %s", shortenHome(target))
		return m, nil
	}
	return m.startShellCommand(trimmed)
}

func parseSimpleCDCommand(command, currentWorkDir string) (target string, isSimpleCD bool, err error) {
	if strings.ContainsAny(command, "|&;><$`\n") {
		return "", false, nil
	}
	tokens, parseErr := splitArgs(command)
	if parseErr != nil || len(tokens) == 0 || tokens[0] != "cd" {
		return "", false, nil
	}
	if len(tokens) > 2 {
		return "", true, fmt.Errorf("uso: cd [diretório]")
	}
	if len(tokens) == 1 {
		return config.ExpandPath("~"), true, nil
	}
	dest := config.ExpandPath(tokens[1])
	if !filepath.IsAbs(dest) {
		dest = filepath.Join(currentWorkDir, dest)
	}
	return filepath.Clean(dest), true, nil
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
		m.clearCommandCompletions()
		return m, nil
	case "tab":
		if len(m.cmdCompletions) > 0 {
			if m.cmdCompSelected && m.cmdIn.Value() == m.cmdCompletions[m.cmdCompIdx].Insert && len(m.cmdCompletions) > 1 {
				m.cmdCompIdx = (m.cmdCompIdx + 1) % len(m.cmdCompletions)
			}
			item := m.cmdCompletions[m.cmdCompIdx]
			m.cmdIn.SetValue(item.Insert)
			m.cmdIn.CursorEnd()
			if strings.HasSuffix(item.Insert, " ") {
				m.refreshCommandCompletions()
			} else {
				m.cmdCompSelected = true
			}
		}
		return m, nil
	case "shift+tab":
		if len(m.cmdCompletions) > 0 {
			m.cmdCompIdx = (m.cmdCompIdx - 1 + len(m.cmdCompletions)) % len(m.cmdCompletions)
			item := m.cmdCompletions[m.cmdCompIdx]
			m.cmdIn.SetValue(item.Insert)
			m.cmdIn.CursorEnd()
			m.cmdCompSelected = true
		}
		return m, nil
	case "enter":
		if m.cmdCompSelected && m.cmdCompIdx >= 0 && m.cmdCompIdx < len(m.cmdCompletions) {
			item := m.cmdCompletions[m.cmdCompIdx]
			if item.NeedsArg {
				m.cmdIn.SetValue(item.Insert)
				m.cmdIn.CursorEnd()
				m.refreshCommandCompletions()
				return m, nil
			}
			raw := item.Insert
			m.mode = ModeNormal
			m.cmdIn.Blur()
			m.cmdIn.SetValue("")
			m.resetShellHistoryNav()
			m.clearCommandCompletions()
			return m.executeCommand(raw)
		}
		raw := m.cmdIn.Value()
		m.mode = ModeNormal
		m.cmdIn.Blur()
		m.cmdIn.SetValue("")
		m.resetShellHistoryNav()
		m.clearCommandCompletions()
		return m.executeCommand(raw)
	case "up", "ctrl+p":
		if strings.HasPrefix(strings.TrimLeft(m.cmdIn.Value(), " \t"), "!") {
			m.navigateShellHistory(-1)
			return m, nil
		}
		if len(m.cmdCompletions) > 0 {
			if !m.cmdCompSelected {
				m.cmdCompIdx = len(m.cmdCompletions) - 1
			} else {
				m.cmdCompIdx = (m.cmdCompIdx - 1 + len(m.cmdCompletions)) % len(m.cmdCompletions)
			}
			m.cmdCompSelected = true
			return m, nil
		}
	case "down", "ctrl+n":
		if m.shellHistIdx >= 0 || strings.HasPrefix(strings.TrimLeft(m.cmdIn.Value(), " \t"), "!") {
			m.navigateShellHistory(1)
			return m, nil
		}
		if len(m.cmdCompletions) > 0 {
			if !m.cmdCompSelected {
				m.cmdCompIdx = 0
			} else {
				m.cmdCompIdx = (m.cmdCompIdx + 1) % len(m.cmdCompletions)
			}
			m.cmdCompSelected = true
			return m, nil
		}
	}
	prev := m.cmdIn.Value()
	var cmd tea.Cmd
	m.cmdIn, cmd = m.cmdIn.Update(msg)
	if m.cmdIn.Value() != prev {
		m.resetShellHistoryNav()
		m.refreshCommandCompletions()
	}
	return m, cmd
}

func (m *AppModel) buildCompletionContext() CompletionContext {
	ctx := CompletionContext{
		Agents:        make([]string, 0, len(m.cfg.Agents)),
		AgentDescs:    make(map[string]string, len(m.cfg.Agents)),
		SessionTitles: make(map[string]string),
	}
	for _, a := range m.cfg.Agents {
		ctx.Agents = append(ctx.Agents, a.Name)
		ctx.AgentDescs[a.Name] = fmt.Sprintf("%s/%s — %s", a.Role, a.Mode, a.Description)
	}
	seenMD := make(map[string]struct{})
	addMDs := func(root string) {
		for _, f := range collectMarkdownFiles(root, false) {
			rel, err := filepath.Rel(root, f)
			if err != nil {
				rel = filepath.Base(f)
			}
			if _, dup := seenMD[rel]; dup {
				continue
			}
			seenMD[rel] = struct{}{}
			ctx.MarkdownFiles = append(ctx.MarkdownFiles, rel)
		}
	}
	if m.session != nil {
		addMDs(m.session.Meta.WorkDir)
		addMDs(m.session.Meta.ResearchDir)
	}
	if metas, err := m.sessions.List(); err == nil {
		for _, meta := range metas {
			ctx.SessionIDs = append(ctx.SessionIDs, meta.ID)
			if meta.HasTitle() {
				ctx.SessionTitles[meta.ID] = meta.DisplayTitle()
			}
		}
	}
	for _, c := range session.CollectDirectoryCandidates(m.cfg.FavoriteDirs, m.dirHistory.List(), m.session.Meta.WorkDir) {
		ctx.Dirs = append(ctx.Dirs, shortenHome(c.Path))
	}
	return ctx
}

func (m *AppModel) refreshCommandCompletions() {
	m.cmdCompletions = CompleteCommand(m.cmdIn.Value(), m.buildCompletionContext())
	m.cmdCompIdx = 0
	m.cmdCompSelected = false
	m.relayout()
}

func (m *AppModel) clearCommandCompletions() {
	m.cmdCompletions = nil
	m.cmdCompIdx = 0
	m.cmdCompSelected = false
	m.relayout()
}

func (m *AppModel) renderCommandCompletions() string {
	maxVis := m.completionBoxHeight()
	if maxVis <= 0 {
		return ""
	}
	start := 0
	if m.cmdCompIdx >= maxVis {
		start = m.cmdCompIdx - maxVis + 1
	}
	end := min(len(m.cmdCompletions), start+maxVis)
	rowW := max(10, m.width)

	var rows []string
	for i := start; i < end; i++ {
		item := m.cmdCompletions[i]
		prefix := "  "
		if i == m.cmdCompIdx {
			prefix = "▸ "
		}
		line := prefix + item.Label
		if item.Description != "" {
			line += "  — " + item.Description
		}
		line = truncateRunes(line, rowW)
		if i == m.cmdCompIdx {
			rows = append(rows, m.styles.PickerSelected.Width(rowW).Render(line))
		} else {
			rows = append(rows, m.styles.CommandBar.Width(rowW).Render(line))
		}
	}
	return strings.Join(rows, "\n")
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

func (m *AppModel) updateConfirmAgentSwitch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch strings.ToLower(msg.String()) {
	case "esc":
		m.pendingSwitchFrom = ""
		m.pendingSwitchAgent = ""
		m.pendingSwitchModel = ""
		m.pendingSwitchChoice = 0
		m.mode = ModeNormal
		m.statusMsg = fmt.Sprintf("Troca de agente cancelada; mantido %s.", m.activeAgentName())
		return m, nil
	case "left", "right", "up", "down", "h", "l", "tab", "shift+tab":
		m.pendingSwitchChoice = 1 - m.pendingSwitchChoice
		return m, nil
	case "o":
		return m.completeAgentSwitch(false)
	case "s":
		return m.completeAgentSwitch(true)
	case "enter":
		return m.completeAgentSwitch(m.pendingSwitchChoice == 1)
	}
	return m, nil
}

func (m *AppModel) completeAgentSwitch(shareContext bool) (tea.Model, tea.Cmd) {
	fromAgent := m.pendingSwitchFrom
	targetAgent := m.pendingSwitchAgent
	targetModel := m.pendingSwitchModel
	m.pendingSwitchFrom = ""
	m.pendingSwitchAgent = ""
	m.pendingSwitchModel = ""
	m.pendingSwitchChoice = 0
	m.mode = ModeNormal

	var sharedPacket string
	prevTitle := ""
	if shareContext {
		sharedPacket = buildSharedContextPacket(m.session)
		if m.session != nil {
			prevTitle = m.session.Meta.DisplayTitle()
		}
	}

	m.closeAllAgentProcs()
	fresh, err := m.sessions.New(m.session.Meta.ResearchDir, m.session.Meta.WorkDir, targetAgent)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.session = fresh
	m.historyWidth = 0
	m.pendingSharedContext = ""

	if err := m.switchAgentWithModel(targetAgent, targetModel); err != nil {
		m.errMsg = err.Error()
		return m, nil
	}

	if shareContext && sharedPacket != "" {
		m.pendingSharedContext = sharedPacket
		notice := fmt.Sprintf("Novo teleport aberto com `%s` (contexto compartilhado de `%s` / `%s`).", targetAgent, fromAgent, prevTitle)
		_ = m.sessions.AppendMessage(m.session, session.Message{
			Role:    session.RoleSystem,
			Agent:   targetAgent,
			Dir:     m.activeDir(),
			Content: notice,
		})
		chatTab := m.ensureChatTab()
		chatTab.Title = targetAgent
		chatTab.AgentProcName = ""
		chatTab.AutoScroll = true
		m.historyWidth = 0
		m.relayout()
		m.refreshChatTab(false)
		m.statusMsg = fmt.Sprintf("Novo teleport com %s criado (SHARE CONTEXT ativo).", targetAgent)
		return m, nil
	}

	if chatTab, _ := m.findChatTab(); chatTab != nil {
		chatTab.Title = targetAgent
		chatTab.AgentProcName = ""
		chatTab.AutoScroll = true
		m.refreshChatTab(true)
	}
	m.relayout()
	m.statusMsg = fmt.Sprintf("Novo teleport criado com %s (sem contexto herdado).", targetAgent)
	return m, nil
}

func buildSharedContextPacket(s *session.Session) string {
	if s == nil || len(s.Messages) == 0 {
		return ""
	}
	var entries []string
	for _, msg := range s.Messages {
		role := msg.EffectiveRole()
		if role != session.RoleUser && role != session.RoleAgent {
			continue
		}
		label := "Usuário"
		if role == session.RoleAgent {
			label = fmt.Sprintf("Agente (%s)", msg.Agent)
		}
		body := strings.TrimSpace(msg.Content)
		if body == "" {
			continue
		}
		entries = append(entries, fmt.Sprintf("%s:\n%s", label, body))
	}
	if len(entries) == 0 {
		return ""
	}

	const maxContextRunes = 12000
	var header strings.Builder
	if s.Meta.HasTitle() {
		header.WriteString(fmt.Sprintf("Assunto: %s\n", s.Meta.DisplayTitle()))
	}
	header.WriteString(fmt.Sprintf("Sessão anterior: %s\n\n", s.Meta.ID))

	// Mantém as mensagens mais recentes dentro do limite de tamanho seguro.
	var selected []string
	used := len([]rune(header.String()))
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		entryLen := len([]rune(entry)) + 2
		if used+entryLen > maxContextRunes && len(selected) > 0 {
			break
		}
		if used+entryLen > maxContextRunes {
			entry = truncateRunes(entry, max(200, maxContextRunes-used))
		}
		selected = append(selected, entry)
		used += len([]rune(entry)) + 2
	}
	// Reverte para ordem cronológica.
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return header.String() + strings.Join(selected, "\n\n")
}

func formatPromptWithSharedContext(sharedContext, userPrompt string) string {
	return fmt.Sprintf("[Contexto compartilhado da conversa anterior]\n%s\n[/Contexto compartilhado]\n\nNova mensagem do usuário:\n%s",
		strings.TrimSpace(sharedContext), userPrompt)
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
	tab := m.currentTab()
	if tab.VistaLazyActive && len(tab.VistaPages) > 0 {
		q := strings.ToLower(m.searchQuery)
		var matchingPages []int
		for idx, pageSrc := range tab.VistaPages {
			if strings.Contains(strings.ToLower(pageSrc), q) {
				matchingPages = append(matchingPages, idx)
			}
		}
		if len(matchingPages) > 0 {
			targetPage := matchingPages[m.searchIdx%len(matchingPages)]
			_ = m.jumpToVistaPage(tab, targetPage)
		}
		m.statusMsg = fmt.Sprintf("Busca %q: %d/%d", m.searchQuery, m.searchIdx+1, len(m.searchLines))
		return
	}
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
		tab := m.openDocTab("[ajuda]", "help", m.helpMarkdown())
		m.statusMsg = "Ajuda exibida (Ctrl+w fecha)."
		if m.vistaActiveLastRender {
			return m, m.startTypewriter(tab, tab.RawContent, 0)
		}
		return m, nil

	case CmdShell:
		return m.executeShellInput(cmd.ShellCmd)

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
		if err := m.requestSwitchAgent(cmd.AgentName, cmd.AgentModel); err != nil {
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
			return m, m.openMarkdownPicker(OverlayViewPicker, "Visualizar arquivo .md (~/.marshell/docs)")
		}
		return m.openMarkdownView(cmd.FilePath)

	case CmdVista:
		return m.handleVistaCommand(cmd)

	case CmdReset:
		return m.handleReset()

	case CmdSession:
		return m.handleSessionCommand(cmd)
	}

	return m, nil
}

// --- Fase 3: Executor :!cmd em sub-página persistente de texto puro ---

func (m *AppModel) startShellCommand(command string) (tea.Model, tea.Cmd) {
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
	runID := m.shellRunID

	// Reutiliza a sub-página atual se estiver vazia; caso contrário, abre nova sub-página
	// preservando comandos/servidores em execução e saídas anteriores nas outras sub-páginas.
	var tab *Tab
	cur := m.currentTab()
	if cur.Kind == TabEmpty {
		tab = cur
	} else {
		m.nextTabID++
		tab = newEmptyTab(m.nextTabID, max(10, m.width), m.viewportHeightFor(&Tab{Kind: TabShell}))
		m.tabs = append(m.tabs, tab)
		m.activeTab = len(m.tabs) - 1
	}

	tab.Kind = TabShell
	tab.Title = command
	tab.ShellCmd = command
	tab.ShellDir = dir
	tab.ShellBuf.Reset()
	tab.clearVistaLazy()
	tab.ShellRunning = true
	tab.ShellRunID = runID
	tab.ShellCh = ch
	tab.ShellCancel = cancel
	tab.ShellExitInfo = "executando..."
	tab.ShellLastVistaRender = time.Time{}
	tab.AutoScroll = m.vista == nil || !m.vista.Enabled()
	tab.RawContent = ""
	tab.Viewport.SetContent("(executando...)")
	tab.Viewport.GotoTop()

	m.relayout()
	m.statusMsg = fmt.Sprintf("Executando %s em %s (Ctrl+c cancela, Ctrl+w fecha)", command, shortenHome(dir))

	return m, tea.Batch(waitShellChunk(runID, ch), m.spin.Tick)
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
	tab, idx := m.findShellTabByRunID(msg.runID)
	if tab == nil {
		return m, nil
	}
	if msg.chunk.Text != "" {
		tab.ShellBuf.WriteString(msg.chunk.Text)
		if !msg.chunk.Done {
			if m.vista != nil && m.vista.Enabled() {
				width := max(20, m.width)
				height := max(3, tab.Viewport.Height)
				pages := renderer.PaginateShellBuffer(tab.ShellCmd, tab.ShellBuf.String(), width, height, m.vista.StaticArgs())
				tab.VistaPages = pages
				tab.VistaPageW = width
				tab.VistaPageH = height
				if tab.VistaPageIdx >= len(pages) {
					tab.VistaPageIdx = max(0, len(pages)-1)
				}
				// Se a página atual (padrão: Página 1) já atingiu o limite e já foi renderizada,
				// trava o terminal sem continuar renderizando nem descer; todo o resto fica no buffer.
				pageLocked := tab.VistaLazyActive &&
					tab.VistaRenderedPage == tab.VistaPageIdx &&
					len(pages) > tab.VistaPageIdx &&
					tab.VistaRenderedSrc == pages[tab.VistaPageIdx]
				if !pageLocked {
					now := time.Now()
					if tab.ShellLastVistaRender.IsZero() || now.Sub(tab.ShellLastVistaRender) >= shellVistaRenderInterval {
						m.renderShellTab(tab, true, false)
						tab.ShellLastVistaRender = now
					}
				}
			} else {
				m.renderShellTab(tab, false, false)
			}
		}
	}
	if msg.chunk.Done {
		tab.ShellRunning = false
		if tab.ShellCancel != nil {
			tab.ShellCancel()
			tab.ShellCancel = nil
		}
		if tab.ShellBuf.Len() == 0 {
			tab.ShellBuf.WriteString("(sem saída)")
		}
		if msg.chunk.Err != nil {
			tab.ShellExitInfo = fmt.Sprintf("exit %d (%s)", msg.chunk.ExitCode, msg.chunk.Duration.Round(time.Millisecond))
		} else {
			tab.ShellExitInfo = fmt.Sprintf("exit 0 (%s)", msg.chunk.Duration.Round(time.Millisecond))
		}
		usedVista, didRender := m.renderShellTab(tab, true, false)
		if idx == m.activeTab {
			m.statusMsg = fmt.Sprintf("%s concluído (%s) — Ctrl+w fecha", tab.ShellCmd, tab.ShellExitInfo)
			if usedVista && didRender {
				return m, m.startTypewriter(tab, tab.RawContent, 0)
			}
		}
		return m, nil
	}
	return m, waitShellChunk(msg.runID, tab.ShellCh)
}

func (m *AppModel) renderShellTab(tab *Tab, allowVista, forceRender bool) (bool, bool) {
	if tab == nil || tab.Kind != TabShell {
		return false, false
	}
	raw := tab.ShellBuf.String()
	if allowVista && m.vista != nil && m.vista.Enabled() && strings.TrimSpace(raw) != "" {
		width := max(20, m.width)
		height := max(3, tab.Viewport.Height)
		pages := renderer.PaginateShellBuffer(tab.ShellCmd, raw, width, height, m.vista.StaticArgs())
		if len(pages) > 0 {
			usedVista, didRender := m.syncVistaLazyBuffer(tab, pages, forceRender)
			if usedVista {
				return true, didRender
			}
		}
	}

	tab.clearVistaLazy()
	m.vistaActiveLastRender = false
	tab.RawContent = raw
	wasAtBottom := tab.Viewport.AtBottom()
	savedOffset := tab.Viewport.YOffset
	tab.Viewport.SetContent(raw)
	if tab.AutoScroll || wasAtBottom {
		tab.Viewport.GotoBottom()
		tab.AutoScroll = true
	} else {
		tab.Viewport.SetYOffset(savedOffset)
	}
	return false, false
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

func (m *AppModel) modelsForCommand(command string) []agent.ModelOption {
	key := strings.ToLower(strings.TrimSpace(command))
	if key == "" {
		return nil
	}
	if cached, ok := m.discoveredModels[key]; ok {
		return cached
	}
	if m.modelDiscoverer == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	models, err := m.modelDiscoverer(ctx, command)
	if err != nil {
		// Guarda slice vazio para evitar retries bloqueantes a cada Ctrl+a se o binário não existir.
		m.discoveredModels[key] = nil
		return nil
	}
	m.discoveredModels[key] = models
	return models
}

func (m *AppModel) openAgentPicker() tea.Cmd {
	items := make([]PickerItem, 0, len(m.cfg.Agents)*4)
	curAgent := m.activeAgentName()
	curModel := m.activeAgentModel()

	for _, a := range m.cfg.Agents {
		baseTag := fmt.Sprintf("%s/%s", a.Role, a.Mode)
		if a.DangerouslySkipPerms {
			baseTag += "/yolo"
		}
		tag := baseTag
		if a.Name == curAgent && (curModel == "" || curModel == a.Model) {
			tag += "*"
		}
		detail := a.Description
		if a.Model != "" {
			if detail != "" {
				detail = fmt.Sprintf("[%s] %s", a.Model, detail)
			} else {
				detail = fmt.Sprintf("[%s]", a.Model)
			}
		}
		items = append(items, PickerItem{
			Label:  a.Name,
			Value:  a.Name,
			Tag:    tag,
			Detail: detail,
		})

		for _, mo := range m.modelsForCommand(a.Command) {
			mTag := baseTag
			if a.Name == curAgent && curModel == mo.ID {
				mTag += "*"
			}
			mDetail := mo.Display
			if mDetail == "" || mDetail == mo.ID {
				mDetail = a.Description
			} else if strings.Contains(strings.ToLower(a.Description), "não recomendado") {
				mDetail += " • não recomendado"
			}
			items = append(items, PickerItem{
				Label:  fmt.Sprintf("%s :: %s", a.Name, mo.ID),
				Value:  a.Name + "\x00" + mo.ID,
				Tag:    mTag,
				Detail: mDetail,
			})
		}
	}
	m.overlay = OverlayAgentPicker
	return m.picker.Open("Selecionar Agente e Modelo (/agent • Ctrl+a)", items)
}

func (m *AppModel) openMarkdownPicker(kind OverlayKind, title string) tea.Cmd {
	skipInstructions := kind == OverlayDispatchPicker
	seen := make(map[string]struct{})
	var items []PickerItem

	addDir := func(root, tag string) {
		if root == "" {
			return
		}
		for _, f := range collectMarkdownFiles(root, skipInstructions) {
			clean := filepath.Clean(f)
			if _, dup := seen[clean]; dup {
				continue
			}
			seen[clean] = struct{}{}
			rel, err := filepath.Rel(root, f)
			if err != nil {
				rel = filepath.Base(f)
			}
			items = append(items, PickerItem{
				Label: rel,
				Value: clean,
				Tag:   tag,
			})
		}
	}

	if kind == OverlayDispatchPicker {
		addDir(m.session.Meta.ResearchDir, "md")
	} else {
		addDir(m.session.Meta.WorkDir, "work")
		addDir(m.session.Meta.ResearchDir, "docs")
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
		if agentName, modelID, hasModel := strings.Cut(item.Value, "\x00"); hasModel {
			if err := m.requestSwitchAgent(agentName, modelID); err != nil {
				m.errMsg = err.Error()
			}
		} else if err := m.requestSwitchAgent(item.Value, ""); err != nil {
			m.errMsg = err.Error()
		}
	case OverlayDispatchPicker:
		targetAgent := m.pendingDispatchAgent
		m.pendingDispatchAgent = ""
		return m.dispatchMarkdown(targetAgent, item.Value)
	case OverlayViewPicker:
		return m.openMarkdownView(item.Value)
	case OverlayVistaPicker:
		return m.playVistaFile(item.Value)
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
	return nil
}

func agentProvider(ac *config.AgentConfig) string {
	if ac == nil {
		return ""
	}
	if isAgyAgent(ac) {
		return "agy"
	}
	if isAichatAgent(ac) {
		return "aichat"
	}
	return strings.ToLower(filepath.Base(strings.TrimSpace(ac.Command)))
}

func (m *AppModel) hasActiveConversation() bool {
	if m.session != nil {
		for _, msg := range m.session.Messages {
			r := msg.EffectiveRole()
			if r == session.RoleUser || r == session.RoleAgent {
				return true
			}
		}
	}
	for _, tab := range m.tabs {
		if tab.AgentProc != nil && tab.AgentProc.Alive() {
			return true
		}
	}
	return false
}

// requestSwitchAgent troca o agente ativo; ao alternar entre provedores distintos
// (ex: agy <-> aichat) no meio de uma conversa, abre confirmação OK / SHARE CONTEXT.
func (m *AppModel) requestSwitchAgent(name, model string) error {
	targetCfg, ok := m.cfg.FindAgent(name)
	if !ok {
		return fmt.Errorf("agente %q não configurado", name)
	}
	curCfg := m.currentAgentConfig()
	curProv := agentProvider(curCfg)
	newProv := agentProvider(targetCfg)
	if curCfg != nil && curProv != "" && newProv != "" && curProv != newProv && m.hasActiveConversation() {
		m.pendingSwitchFrom = curCfg.Name
		m.pendingSwitchAgent = targetCfg.Name
		m.pendingSwitchModel = strings.TrimSpace(model)
		m.pendingSwitchChoice = 0
		m.mode = ModeConfirmAgentSwitch
		m.statusMsg = fmt.Sprintf("Mudando %s → %s: novo teleport não herda contexto (OK ou SHARE CONTEXT).", curCfg.Name, targetCfg.Name)
		return nil
	}
	if strings.TrimSpace(model) != "" {
		return m.switchAgentWithModel(name, model)
	}
	return m.switchAgent(name)
}

func (m *AppModel) switchAgent(name string) error {
	ac, ok := m.cfg.FindAgent(name)
	if !ok {
		return fmt.Errorf("agente %q não configurado", name)
	}
	m.session.Meta.ActiveAgent = ac.Name
	m.session.Meta.ActiveModel = ac.Model
	_ = m.sessions.SaveMeta(m.session)
	extra := ""
	if ac.Model != "" {
		extra += " | modelo: " + ac.Model
	}
	if ac.DangerouslySkipPerms {
		extra += " [YOLO]"
	}
	m.statusMsg = fmt.Sprintf("Agente ativo: %s (%s)%s — dir: %s", ac.Name, ac.Role, extra, shortenHome(m.activeDir()))
	return nil
}

func (m *AppModel) switchAgentWithModel(name, model string) error {
	ac, ok := m.cfg.FindAgent(name)
	if !ok {
		return fmt.Errorf("agente %q não configurado", name)
	}
	model = strings.TrimSpace(model)
	if model != "" && ac.Model != model {
		ac.Model = model
		m.runners[ac.Name] = agent.NewCLIRunner(*ac)
		// Se havia processo persistente desse agente com o modelo antigo, encerra para aplicar o novo modelo.
		for _, tab := range m.tabs {
			if tab.AgentProc != nil && tab.AgentProcName == ac.Name {
				m.closeTabAgentProc(tab)
			}
		}
	}
	return m.switchAgent(name)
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
	tab := m.openDocTab(p, filepath.Base(p), string(data))
	m.statusMsg = fmt.Sprintf("Visualizando %s (Ctrl+w fecha).", shortenHome(p))
	if m.vistaActiveLastRender {
		return m, m.startTypewriter(tab, tab.RawContent, 0)
	}
	return m, nil
}

func (m *AppModel) lastAgentReply() string {
	if m.session == nil {
		return ""
	}
	for i := len(m.session.Messages) - 1; i >= 0; i-- {
		msg := m.session.Messages[i]
		if msg.EffectiveRole() == session.RoleAgent && strings.TrimSpace(msg.Content) != "" {
			return msg.Content
		}
	}
	return ""
}

func (m *AppModel) handleVistaCommand(cmd Command) (tea.Model, tea.Cmd) {
	if cmd.VistaToggle {
		m.finishTypewriter()
		enabled := m.vista.Toggle()
		m.vistaLastErr = ""
		m.historyWidth = 0
		for _, tab := range m.tabs {
			if !enabled {
				tab.clearVistaLazy()
			} else {
				tab.VistaRenderedPage = -1
				tab.VistaRenderedSrc = ""
			}
		}
		m.refreshChatTab(false)
		for _, tab := range m.tabs {
			switch tab.Kind {
			case TabDoc:
				m.renderDocTab(tab, false)
			case TabShell:
				if tab.ShellBuf.Len() > 0 {
					m.renderShellTab(tab, true, true)
				}
			}
		}
		if enabled {
			if m.vistaLastErr != "" {
				m.statusMsg = fmt.Sprintf("vista ativado, mas em fallback: %s", m.vistaLastErr)
			} else {
				m.statusMsg = "Viewport usando vista --static (lazy loading por página + typewriter)."
			}
		} else {
			m.statusMsg = "Viewport usando glamour/texto puro."
		}
		return m, nil
	}

	if cmd.FilePath != "" {
		return m.playVistaFile(cmd.FilePath)
	}

	// Sem argumentos: reproduz o output da aba atual (TabShell ou TabDoc), ou a última resposta do agente;
	// se não houver conteúdo, abre o picker dos .md.
	if cur := m.currentTab(); cur.Kind == TabShell && cur.ShellBuf.Len() > 0 {
		md := renderer.FormatShellOutputAsMarkdown(cur.ShellCmd, cur.ShellBuf.String())
		return m.playVistaContent(md, cur.ShellCmd)
	} else if cur.Kind == TabDoc && strings.TrimSpace(cur.DocRawMD) != "" {
		return m.playVistaContent(cur.DocRawMD, cur.Title)
	}
	if reply := m.lastAgentReply(); reply != "" {
		return m.playVistaContent(reply, "última resposta")
	}
	return m, m.openMarkdownPicker(OverlayVistaPicker, "Vista --play — escolha um .md (~/.marshell/docs)")
}

func (m *AppModel) playVistaFile(rawPath string) (tea.Model, tea.Cmd) {
	p := m.resolveMarkdownPath(rawPath)
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		m.errMsg = fmt.Sprintf("arquivo inválido para vista: %s", p)
		return m, nil
	}
	execCmd, err := m.vista.PreparePlayCmd(p)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	label := shortenHome(p)
	m.statusMsg = fmt.Sprintf("Abrindo %s no vista --play (typewriter)...", label)
	return m, tea.ExecProcess(execCmd, func(execErr error) tea.Msg {
		return vistaPlayDoneMsg{label: label, err: execErr}
	})
}

func (m *AppModel) playVistaContent(content, label string) (tea.Model, tea.Cmd) {
	execCmd, tmpPath, err := m.vista.PreparePlayContentCmd(content)
	if err != nil {
		m.errMsg = err.Error()
		return m, nil
	}
	m.statusMsg = fmt.Sprintf("Reproduzindo %s no vista --play (typewriter)...", label)
	return m, tea.ExecProcess(execCmd, func(execErr error) tea.Msg {
		_ = os.Remove(tmpPath)
		return vistaPlayDoneMsg{label: label, err: execErr}
	})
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

	effectivePrompt := prompt
	if specFile == "" && m.pendingSharedContext != "" {
		effectivePrompt = formatPromptWithSharedContext(m.pendingSharedContext, prompt)
		m.pendingSharedContext = ""
	}

	req := agent.RunRequest{
		Prompt:      effectivePrompt,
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
			m.ensureChatTab()
			m.historyWidth = 0
			m.refreshChatTab(false)
			m.errMsg = err.Error()
			return m, nil
		}

		m.ensureChatTab()
		m.historyWidth = 0
		m.refreshChatTab(false)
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

	// Modo pesquisa persistente em segundo plano: mantém um único processo vivo na aba
	// durante toda a conversa até a aba ser fechada (Ctrl+w), :reset ou Ctrl+c total.
	if specFile == "" && runner.SupportsPersistent() {
		chatTab := m.ensureChatTab()
		if chatTab.AgentProc != nil && chatTab.AgentProc.Alive() && chatTab.AgentProcName == agentName {
			if err := chatTab.AgentProc.SendPrompt(effectivePrompt); err == nil {
				chatTab.AgentBusy = true
				m.agentRunning = true
				m.agentTarget = agentName
				m.agentRunDir = runDir
				m.agentBuf.Reset()
				m.agentErr = nil
				m.streamRendered = ""
				m.streamLastRender = time.Time{}
				chatTab.AutoScroll = true
				m.historyWidth = 0
				m.relayout()
				m.refreshChatTab(false)
				m.statusMsg = fmt.Sprintf("Enviado para %s (mesma conversa em segundo plano — Ctrl+w encerra)...", agentName)
				return m, m.spin.Tick
			}
			// Processo morreu inesperadamente: fecha e reinicia abaixo.
			m.closeTabAgentProc(chatTab)
		} else if chatTab.AgentProc != nil {
			m.closeTabAgentProc(chatTab)
		}

		proc, err := runner.StartPersistent(req)
		if err != nil {
			_ = m.sessions.AppendMessage(m.session, session.Message{
				Role:    session.RoleSystem,
				Agent:   agentName,
				Dir:     runDir,
				Content: fmt.Sprintf("Falha ao iniciar agente persistente `%s`: %v", agentName, err),
			})
			m.historyWidth = 0
			m.refreshChatTab(false)
			m.errMsg = err.Error()
			return m, nil
		}
		if err := proc.SendPrompt(effectivePrompt); err != nil {
			proc.Close()
			_ = m.sessions.AppendMessage(m.session, session.Message{
				Role:    session.RoleSystem,
				Agent:   agentName,
				Dir:     runDir,
				Content: fmt.Sprintf("Falha ao enviar prompt para `%s`: %v", agentName, err),
			})
			m.historyWidth = 0
			m.refreshChatTab(false)
			m.errMsg = err.Error()
			return m, nil
		}

		m.agentRunID++
		runID := m.agentRunID
		chatTab.AgentProc = proc
		chatTab.AgentProcRunID = runID
		chatTab.AgentProcName = agentName
		chatTab.Title = agentName
		chatTab.AgentBusy = true
		m.agentRunning = true
		m.agentTarget = agentName
		m.agentRunDir = runDir
		m.agentBuf.Reset()
		m.agentErr = nil
		m.streamRendered = ""
		m.streamLastRender = time.Time{}
		chatTab.AutoScroll = true
		m.historyWidth = 0
		m.relayout()
		m.refreshChatTab(false)
		m.statusMsg = fmt.Sprintf("Iniciado %s em segundo plano (Ctrl+w encerra)...", agentName)
		return m, tea.Batch(waitPersistentAgentEvent(runID, proc.Events()), m.spin.Tick)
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
		m.ensureChatTab()
		m.historyWidth = 0
		m.refreshChatTab(false)
		m.errMsg = err.Error()
		return m, nil
	}

	chatTab := m.ensureChatTab()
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
	chatTab.AutoScroll = true
	m.historyWidth = 0
	m.relayout()
	m.refreshChatTab(false)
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
	m.ensureChatTab()
	m.historyWidth = 0
	m.refreshChatTab(false)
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

func waitPersistentAgentEvent(runID int, ch <-chan agent.PersistentEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return persistentAgentEventMsg{runID: runID, event: agent.PersistentEvent{Type: agent.PersistentEventExit}}
		}
		return persistentAgentEventMsg{runID: runID, event: ev}
	}
}

func (m *AppModel) handlePersistentAgentEvent(msg persistentAgentEventMsg) (tea.Model, tea.Cmd) {
	tab, idx := m.findPersistentAgentTab(msg.runID)
	if tab == nil || tab.AgentProc == nil {
		return m, nil
	}

	switch msg.event.Type {
	case agent.PersistentEventInit:
		if msg.event.ConversationID != "" {
			tab.AgentConversationID = msg.event.ConversationID
		}
		return m, waitPersistentAgentEvent(msg.runID, tab.AgentProc.Events())

	case agent.PersistentEventChunk:
		if msg.event.Text != "" {
			m.agentBuf.WriteString(msg.event.Text)
			m.updateStreamingViewport()
		}
		return m, waitPersistentAgentEvent(msg.runID, tab.AgentProc.Events())

	case agent.PersistentEventErr:
		m.agentErr = msg.event.Err
		return m, waitPersistentAgentEvent(msg.runID, tab.AgentProc.Events())

	case agent.PersistentEventTurnDone:
		tab.AgentBusy = false
		m.agentRunning = false
		if msg.event.ConversationID != "" {
			tab.AgentConversationID = msg.event.ConversationID
		}

		reply := strings.TrimSpace(m.agentBuf.String())
		if reply == "" && strings.TrimSpace(msg.event.FullResponse) != "" {
			reply = strings.TrimSpace(msg.event.FullResponse)
		}
		runErr := m.agentErr
		m.agentErr = nil
		if runErr != nil {
			if reply != "" {
				reply += "\n\n"
			}
			reply += fmt.Sprintf("> **Aviso:** erro no turno: `%v`", runErr)
			m.errMsg = runErr.Error()
		} else {
			m.errMsg = ""
			if idx == m.activeTab {
				m.statusMsg = fmt.Sprintf("%s concluiu (ativo em segundo plano — Ctrl+w encerra).", tab.AgentProcName)
			}
		}
		if reply == "" {
			reply = "_(agente encerrou o turno sem saída)_"
		}

		_ = m.sessions.AppendMessage(m.session, session.Message{
			Role:    session.RoleAgent,
			Agent:   tab.AgentProcName,
			Dir:     tab.AgentProc.Dir(),
			Content: reply,
		})
		m.agentBuf.Reset()
		m.historyWidth = 0
		didRender := m.refreshChatTab(false)

		var twCmd tea.Cmd
		if m.vistaActiveLastRender && didRender {
			if chatTab, _ := m.findChatTab(); chatTab != nil {
				twCmd = m.startTypewriter(chatTab, chatTab.RawContent, 0)
			}
		}

		// Verificação segura de troca de work_dir sugerida pelo agente.
		if suggested, ok := agent.DetectWorkDirSuggestion(reply); ok {
			isResearch := false
			if ac, found := m.cfg.FindAgent(tab.AgentProcName); found && ac.Role == config.RoleResearch {
				isResearch = true
			}
			cleanCur := filepath.Clean(m.session.Meta.WorkDir)
			cleanSug := filepath.Clean(suggested)
			if cleanSug != cleanCur && (isResearch || agent.NeedsWorkDirConfirm(cleanCur, cleanSug)) {
				m.pendingWorkDir = cleanSug
				m.mode = ModeConfirmDir
			}
		}
		// Mantém o processo vivo em segundo plano escutando os próximos turnos.
		waitCmd := waitPersistentAgentEvent(msg.runID, tab.AgentProc.Events())
		if twCmd != nil {
			return m, tea.Batch(waitCmd, twCmd)
		}
		return m, waitCmd

	case agent.PersistentEventExit:
		wasBusy := tab.AgentBusy
		agentName := tab.AgentProcName
		dir := tab.AgentProc.Dir()
		tab.AgentProc = nil
		tab.AgentProcRunID = 0
		tab.AgentConversationID = ""
		tab.AgentBusy = false
		if wasBusy {
			m.agentRunning = false
			reply := strings.TrimSpace(m.agentBuf.String())
			if msg.event.Err != nil {
				if reply != "" {
					reply += "\n\n"
				}
				reply += fmt.Sprintf("> **Aviso:** processo encerrado: `%v`", msg.event.Err)
				m.errMsg = msg.event.Err.Error()
			}
			if reply != "" {
				_ = m.sessions.AppendMessage(m.session, session.Message{
					Role:    session.RoleAgent,
					Agent:   agentName,
					Dir:     dir,
					Content: reply,
				})
			}
			m.agentBuf.Reset()
			m.historyWidth = 0
			m.refreshChatTab(false)
		} else if msg.event.Err != nil {
			m.errMsg = msg.event.Err.Error()
		}
		return m, nil
	}
	return m, waitPersistentAgentEvent(msg.runID, tab.AgentProc.Events())
}

func (m *AppModel) handleAgentChunk(msg agentChunkMsg) (tea.Model, tea.Cmd) {
	if msg.runID != m.agentRunID {
		return m, nil
	}
	switch msg.event.Type {
	case agent.EventChunk:
		if msg.event.Text != "" {
			m.agentBuf.WriteString(msg.event.Text)
			m.updateStreamingViewport()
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
		didRender := m.refreshChatTab(false)

		var twCmd tea.Cmd
		if m.vistaActiveLastRender && didRender {
			if chatTab, _ := m.findChatTab(); chatTab != nil {
				twCmd = m.startTypewriter(chatTab, chatTab.RawContent, 0)
			}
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
		return m, twCmd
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

func isAichatAgent(ac *config.AgentConfig) bool {
	if ac == nil {
		return false
	}
	if filepath.Base(strings.TrimSpace(ac.Command)) == "aichat" {
		return true
	}
	return strings.HasPrefix(strings.ToLower(ac.Name), "aichat")
}

func (m *AppModel) handleReset() (tea.Model, tea.Cmd) {
	agentName := m.activeAgentName()
	ac := m.currentAgentConfig()

	// Para agentes agy e aichat (sessão por session_id), rotaciona o session_id e arquiva
	// o JSONL anterior em vez de tocar em pastas globais como ~/.gemini ou ~/.marshell.
	if isAgyAgent(ac) || isAichatAgent(ac) {
		m.closeAllAgentProcs()
		m.pendingSharedContext = ""
		oldID := m.session.Meta.ID
		archived, fresh, err := m.sessions.RotateSession(m.session)
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.session = fresh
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
		if chatTab, _ := m.findChatTab(); chatTab != nil {
			chatTab.AutoScroll = true
			m.refreshChatTab(true)
		}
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
	m.refreshChatTab(false)
	m.statusMsg = fmt.Sprintf("Contexto de %s resetado localmente.", agentName)
	return m, nil
}

func (m *AppModel) handleSessionCommand(cmd Command) (tea.Model, tea.Cmd) {
	switch cmd.SessionAction {
	case "new":
		m.closeAllAgentProcs()
		m.pendingSharedContext = ""
		s, err := m.sessions.NewNamed(cmd.SessionName, m.session.Meta.ResearchDir, m.session.Meta.WorkDir, m.activeAgentName())
		if err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.session = s
		m.historyWidth = 0
		if chatTab, _ := m.findChatTab(); chatTab != nil {
			chatTab.AutoScroll = true
			m.refreshChatTab(true)
		}
		m.relayout()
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
		m.refreshChatTab(false)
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
	m.closeAllAgentProcs()
	m.pendingSharedContext = ""
	m.session = s
	if s.Meta.WorkDir != "" {
		if info, err := os.Stat(s.Meta.WorkDir); err == nil && info.IsDir() {
			_ = os.Chdir(s.Meta.WorkDir)
		}
		_ = m.dirHistory.Record(s.Meta.WorkDir)
		m.persistCwdFile()
	}
	m.historyWidth = 0
	if len(s.Messages) > 0 {
		chatTab := m.ensureChatTab()
		chatTab.AutoScroll = true
		m.relayout()
		m.refreshChatTab(false)
	} else {
		m.relayout()
		m.refreshChatTab(true)
	}
	if s.Meta.HasTitle() {
		m.statusMsg = fmt.Sprintf("Sessão %q (%s) carregada (%d mensagens).", s.Meta.DisplayTitle(), s.Meta.ID, len(s.Messages))
	} else {
		m.statusMsg = fmt.Sprintf("Sessão %s carregada (%d mensagens).", s.Meta.ID, len(s.Messages))
	}
	return m, nil
}

// --- Renderização do viewport de chat (TabChat) ---

func (m *AppModel) findTabByID(id int) *Tab {
	for _, tab := range m.tabs {
		if tab.ID == id {
			return tab
		}
	}
	return nil
}

func clampFrameHeight(frame string, maxRows int) string {
	if maxRows <= 0 || frame == "" {
		return frame
	}
	lines := strings.Split(frame, "\n")
	if len(lines) <= maxRows {
		return frame
	}
	return strings.Join(lines[:maxRows], "\n")
}

func visiblePageCharRange(fullText string, yOffset, height int) (int, int) {
	lines := strings.Split(fullText, "\n")
	if len(lines) == 0 {
		return 0, 0
	}
	if yOffset < 0 {
		yOffset = 0
	}
	if yOffset > len(lines) {
		yOffset = len(lines)
	}
	endLine := len(lines)
	if height > 0 && yOffset+height < endLine {
		endLine = yOffset + height
	}
	startChars := 0
	if yOffset > 0 {
		startChars = renderer.CountVisibleNonSpace(strings.Join(lines[:yOffset], "\n"))
	}
	endChars := renderer.CountVisibleNonSpace(strings.Join(lines[:endLine], "\n"))
	return startChars, endChars
}

func (m *AppModel) tabPageInfo(tab *Tab) PageInfo {
	if tab != nil && tab.VistaLazyActive && len(tab.VistaPages) > 0 {
		cur := tab.VistaPageIdx + 1
		if cur < 1 {
			cur = 1
		}
		if cur > len(tab.VistaPages) {
			cur = len(tab.VistaPages)
		}
		return PageInfo{Current: cur, Total: len(tab.VistaPages)}
	}
	if tab == nil {
		return PageInfo{Current: 1, Total: 1}
	}
	return ViewportPage(tab.Viewport)
}

// syncVistaLazyBuffer atualiza a lista de páginas do buffer da aba e renderiza SOB DEMANDA
// apenas a página atual (`tab.VistaPageIdx`) com `--height <vp.Height>`, travando o viewport
// no topo da página sem descer nem re-renderizar quando a página atual já atingiu o limite.
func (m *AppModel) syncVistaLazyBuffer(tab *Tab, pages []string, forceRender bool) (bool, bool) {
	if tab == nil || m.vista == nil || !m.vista.Enabled() || len(pages) == 0 {
		return false, false
	}
	width := max(20, m.width)
	height := max(3, tab.Viewport.Height)
	tab.VistaPages = pages
	tab.VistaPageW = width
	tab.VistaPageH = height
	if tab.VistaPageIdx < 0 {
		tab.VistaPageIdx = 0
	}
	if tab.VistaPageIdx >= len(pages) {
		tab.VistaPageIdx = len(pages) - 1
	}

	pageSrc := pages[tab.VistaPageIdx]
	if !forceRender && tab.VistaLazyActive &&
		tab.VistaRenderedPage == tab.VistaPageIdx &&
		tab.VistaRenderedSrc == pageSrc {
		m.vistaActiveLastRender = true
		return true, false
	}

	out, err := m.vista.RenderStaticPage(context.Background(), pageSrc, width, height)
	if err != nil || out == "" {
		if err != nil {
			m.vistaLastErr = err.Error()
		}
		return false, false
	}
	out = clampFrameHeight(out, height)

	m.vistaActiveLastRender = true
	m.vistaLastErr = ""
	tab.VistaLazyActive = true
	tab.VistaRenderedPage = tab.VistaPageIdx
	tab.VistaRenderedSrc = pageSrc
	tab.RawContent = out
	tab.Viewport.SetContent(out)
	tab.Viewport.GotoTop()
	tab.AutoScroll = false
	return true, true
}

func (m *AppModel) jumpToVistaPage(tab *Tab, targetIdx int) tea.Cmd {
	if tab == nil || !tab.VistaLazyActive || len(tab.VistaPages) == 0 {
		return nil
	}
	if m.twActive {
		m.finishTypewriter()
	}
	if targetIdx < 0 {
		targetIdx = 0
	}
	if targetIdx >= len(tab.VistaPages) {
		targetIdx = len(tab.VistaPages) - 1
	}
	if targetIdx == tab.VistaPageIdx {
		return nil
	}
	tab.VistaPageIdx = targetIdx
	// Invalida cache do vista para garantir nova renderização a cada troca de página.
	m.vista.InvalidateCache()
	usedVista, didRender := m.syncVistaLazyBuffer(tab, tab.VistaPages, true)
	if !usedVista || !didRender {
		return nil
	}
	return m.startTypewriter(tab, tab.RawContent, 0)
}

func (m *AppModel) turnPage(delta int) tea.Cmd {
	if delta == 0 {
		return nil
	}
	if m.twActive {
		m.finishTypewriter()
	}
	tab := m.currentTab()
	if tab.VistaLazyActive && len(tab.VistaPages) > 0 {
		return m.jumpToVistaPage(tab, tab.VistaPageIdx+delta)
	}

	vp := &tab.Viewport
	info := ViewportPage(*vp)
	targetPage := info.Current + delta
	if targetPage < 1 {
		targetPage = 1
	}
	if targetPage > info.Total {
		targetPage = info.Total
	}
	if targetPage == info.Current {
		return nil
	}

	maxOffset := max(0, vp.TotalLineCount()-vp.Height)
	newOffset := (targetPage - 1) * vp.Height
	if targetPage == info.Total || newOffset > maxOffset {
		newOffset = maxOffset
	}
	if newOffset < 0 {
		newOffset = 0
	}
	vp.SetYOffset(newOffset)
	m.syncActiveAutoScroll()
	return nil
}

func (m *AppModel) startTypewriter(tab *Tab, fullText string, baseReveal int) tea.Cmd {
	if tab == nil || strings.TrimSpace(fullText) == "" {
		return nil
	}
	total := renderer.CountVisibleNonSpace(fullText)
	if total <= 0 {
		m.finishTypewriter()
		return nil
	}
	pageStart, pageEnd := visiblePageCharRange(fullText, tab.Viewport.YOffset, tab.Viewport.Height)
	if baseReveal < pageStart {
		baseReveal = pageStart
	}
	targetTotal := pageEnd
	if targetTotal <= 0 || targetTotal > total {
		targetTotal = total
	}
	if baseReveal >= targetTotal {
		m.finishTypewriter()
		return nil
	}
	if baseReveal < 0 {
		baseReveal = 0
	}
	m.twActive = true
	m.twTabID = tab.ID
	m.twFullText = fullText
	m.twBaseReveal = baseReveal
	m.twTotal = targetTotal
	m.twStart = time.Now()
	if m.twSpeed <= 0 {
		m.twSpeed = vistaTypewriterDefaultSpeed
	}

	initial := baseReveal + 1
	if initial > targetTotal {
		initial = targetTotal
	}
	savedOffset := tab.Viewport.YOffset
	tab.Viewport.SetContent(renderer.TypewriterSlice(fullText, initial))
	tab.Viewport.SetYOffset(savedOffset)
	return nextTypewriterTick()
}

func (m *AppModel) handleTypewriterTick(now time.Time) tea.Cmd {
	if !m.twActive {
		return nil
	}
	tab := m.findTabByID(m.twTabID)
	if tab == nil {
		m.twActive = false
		return nil
	}
	elapsed := now.Sub(m.twStart)
	if elapsed < 0 {
		elapsed = 0
	}
	revealed := m.twBaseReveal + int(elapsed.Seconds()*m.twSpeed) + 1
	if revealed >= m.twTotal {
		m.finishTypewriter()
		return nil
	}

	savedOffset := tab.Viewport.YOffset
	tab.Viewport.SetContent(renderer.TypewriterSlice(m.twFullText, revealed))
	tab.Viewport.SetYOffset(savedOffset)
	return nextTypewriterTick()
}

func (m *AppModel) finishTypewriter() {
	if !m.twActive {
		return
	}
	tab := m.findTabByID(m.twTabID)
	full := m.twFullText
	m.twActive = false
	m.twTabID = 0
	m.twFullText = ""
	m.twBaseReveal = 0
	m.twTotal = 0
	if tab != nil && full != "" {
		savedOffset := tab.Viewport.YOffset
		tab.Viewport.SetContent(full)
		tab.Viewport.SetYOffset(savedOffset)
	}
}

func nextTypewriterTick() tea.Cmd {
	return tea.Tick(time.Second/time.Duration(vistaTypewriterFPS), func(t time.Time) tea.Msg {
		return vistaTypewriterTickMsg(t)
	})
}

func (m *AppModel) refreshChatTab(resetTop bool) bool {
	chatTab, _ := m.findChatTab()
	if chatTab == nil {
		return false
	}

	if resetTop {
		chatTab.VistaPageIdx = 0
		chatTab.VistaRenderedPage = -1
		chatTab.VistaRenderedSrc = ""
	}

	renderWidth := max(20, m.width)
	renderHeight := max(3, chatTab.Viewport.Height)

	if m.vista != nil && m.vista.Enabled() && !m.agentRunning {
		rawMD := m.buildConversationMarkdown()
		if strings.TrimSpace(rawMD) == "" {
			chatTab.clearVistaLazy()
			m.renderedHistory = ""
			m.historyWidth = renderWidth
			chatTab.RawContent = ""
			chatTab.Viewport.SetContent("")
			chatTab.Viewport.GotoTop()
			return false
		}
		pages := renderer.PaginateMarkdownBuffer(rawMD, renderWidth, renderHeight, m.vista.StaticArgs())
		if len(pages) > 0 {
			force := m.historyWidth != renderWidth || chatTab.VistaPageW != renderWidth || chatTab.VistaPageH != renderHeight
			usedVista, didRender := m.syncVistaLazyBuffer(chatTab, pages, force)
			if usedVista {
				m.renderedHistory = chatTab.RawContent
				m.historyWidth = renderWidth
				return didRender
			}
		}
	}

	chatTab.clearVistaLazy()
	m.vistaActiveLastRender = false
	if m.historyWidth != renderWidth {
		rawMD := m.buildConversationMarkdown()
		if rawMD == "" {
			m.renderedHistory = ""
		} else {
			m.md.SetWidth(max(20, renderWidth-2))
			m.renderedHistory = m.md.Render(rawMD)
		}
		m.historyWidth = renderWidth
	}

	content := m.renderedHistory
	if m.agentRunning {
		content = m.appendStreamingBlock(content)
	}
	chatTab.RawContent = content

	wasAtBottom := chatTab.Viewport.AtBottom()
	savedOffset := chatTab.Viewport.YOffset
	chatTab.Viewport.SetContent(content)
	if resetTop {
		chatTab.Viewport.GotoTop()
		chatTab.AutoScroll = chatTab.Viewport.AtBottom()
	} else if chatTab.AutoScroll || wasAtBottom {
		chatTab.Viewport.GotoBottom()
		chatTab.AutoScroll = true
	} else {
		chatTab.Viewport.SetYOffset(savedOffset)
	}
	return false
}

func (m *AppModel) updateStreamingViewport() {
	chatTab, _ := m.findChatTab()
	if chatTab == nil {
		return
	}
	if m.vista != nil && m.vista.Enabled() {
		// Salva tudo no buffer completo da conversa + streaming e mantém travado na página atual
		// sem continuar renderizando ou descendo após a Página 1 atingir o limite.
		width := max(20, m.width)
		height := max(3, chatTab.Viewport.Height)
		rawMD := m.buildConversationMarkdown()
		streamRaw := m.agentBuf.String()
		if streamRaw != "" {
			if rawMD != "" {
				rawMD += "\n\n---\n\n"
			}
			rawMD += fmt.Sprintf("### Agente `%s` (streaming...)\n\n%s", m.agentTarget, streamRaw)
		}
		pages := renderer.PaginateMarkdownBuffer(rawMD, width, height, m.vista.StaticArgs())
		if len(pages) > 0 {
			chatTab.VistaPages = pages
			chatTab.VistaPageW = width
			chatTab.VistaPageH = height
			if chatTab.VistaPageIdx >= len(pages) {
				chatTab.VistaPageIdx = max(0, len(pages)-1)
			}
			pageLocked := chatTab.VistaLazyActive &&
				chatTab.VistaRenderedPage == chatTab.VistaPageIdx &&
				chatTab.VistaRenderedSrc == pages[chatTab.VistaPageIdx]
			if !pageLocked {
				now := time.Now()
				if m.streamLastRender.IsZero() || now.Sub(m.streamLastRender) >= streamRenderInterval {
					_, _ = m.syncVistaLazyBuffer(chatTab, pages, false)
					m.streamLastRender = now
				}
			}
			return
		}
	}

	now := time.Now()
	raw := m.agentBuf.String()
	if raw != "" && (m.streamLastRender.IsZero() || now.Sub(m.streamLastRender) >= streamRenderInterval) {
		m.streamRendered = m.md.Render(raw)
		m.streamLastRender = now
	}
	content := m.appendStreamingBlock(m.renderedHistory)
	chatTab.RawContent = content
	wasAtBottom := chatTab.Viewport.AtBottom()
	chatTab.Viewport.SetContent(content)
	if chatTab.AutoScroll || wasAtBottom {
		chatTab.Viewport.GotoBottom()
		chatTab.AutoScroll = true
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
		return ""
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

func (m *AppModel) helpMarkdown() string {
	sessionDisplay := fmt.Sprintf("`%s`", m.session.Meta.ID)
	if m.session.Meta.HasTitle() {
		sessionDisplay = fmt.Sprintf("%s (`%s`)", m.session.Meta.DisplayTitle(), m.session.Meta.ID)
	}
	var cmdLines strings.Builder
	for _, sp := range AllCommandSpecs() {
		cmdLines.WriteString(fmt.Sprintf("- `%s` — %s\n", sp.Usage, sp.Description))
	}
	return fmt.Sprintf(`# marshell

Orquestrador TUI de subagentes com separação explícita de diretórios:

- **Sessão:** %s
- **Pesquisa (.md):** `+"`%s`"+`
- **Diretório atual (work_dir):** `+"`%s`"+`
- **Agente ativo:** `+"`%s`"+`

## Atalhos (NORMAL)
- `+"`←` / `→`"+` ou `+"`j` / `l`"+` (também `+"`PgUp` / `PgDn`"+`, `+"`Ctrl+b`"+`) — página anterior / próxima página (re-renderiza o `+"`vista`"+` a cada página)
- `+"`↑` / `↓`"+` ou `+"`k`"+` — rolar linha
- `+"`Ctrl+d` / `Ctrl+u`"+` — meia página
- `+"`g` / `G`"+` — início / fim
- `+"`Ctrl+f`"+` — buscar no buffer (`+"`n` / `N`"+` próxima/anterior)
- `+"`Alt+1`..`Alt+9`"+` — alternar sub-página (`+"`1/1 - [cmd]`"+`)
- `+"`Ctrl+t`"+` — abrir nova sub-página vazia
- `+"`Ctrl+w`"+` — fechar sub-página atual (encerra o comando ou pesquisa em segundo plano dela)
- `+"`i`"+` — entrar em `+"`INSERT - CMD`"+` ou `+"`INSERT - AGENT`"+`
- `+"`Alt+w`"+` — alternar entre modo `+"`CMD`"+` (comandos shell) e `+"`AGENT`"+` (prompts para subagentes)
- `+"`/`"+` — entrar em `+"`COMMAND`"+` com autocompletion (`+"`Tab`"+` completa, `+"`↑`/`↓`"+` navega)
- `+"`/?`"+` — abrir esta ajuda
- `+"`Ctrl+p`"+` — picker fuzzy Telescope (`+"`/dir`"+`)
- `+"`Ctrl+a`"+` — picker fuzzy de agentes e modelos (`+"`/agent`"+`, inclui `+"`aichat --list-models`"+` e `+"`agy models`"+`)
- `+"`Ctrl+s`"+` — picker fuzzy de sessões (`+"`/session list`"+`)
- `+"`Ctrl+c`"+` — cancela comando/turno ativo ou encerra o marshell

## Todos os comandos de `+"`/`"+`
%s`, sessionDisplay, m.session.Meta.ResearchDir, m.session.Meta.WorkDir, m.activeAgentName(), cmdLines.String())
}

// --- View ---

func (m *AppModel) View() string {
	if !m.ready {
		return "Inicializando marshell..."
	}

	statusLine := m.renderStatusLine()
	bottomBar := m.renderBottomBar()

	if m.mode == ModeConfirmAgentSwitch {
		modal := m.renderAgentSwitchModal()
		centered := lipgloss.Place(m.width, max(3, m.height-2), lipgloss.Center, lipgloss.Center, modal)
		return lipgloss.JoinVertical(lipgloss.Left, centered, statusLine, bottomBar)
	}

	if m.isPickerOverlay() {
		pickerView := m.picker.View(m.width, max(8, m.height-2), m.styles)
		centered := lipgloss.Place(m.width, max(3, m.height-2), lipgloss.Center, lipgloss.Center, pickerView)
		return lipgloss.JoinVertical(lipgloss.Left, centered, statusLine, bottomBar)
	}

	tab := m.currentTab()
	var parts []string
	if tab.Kind == TabShell {
		hdrText := fmt.Sprintf("/! %s   [%s]   %s   (Ctrl+w fecha)", tab.ShellCmd, shortenHome(tab.ShellDir), tab.ShellExitInfo)
		hdr := m.styles.OverlayHeader.Width(m.width).MaxHeight(1).Render(truncateRunes(hdrText, max(10, m.width-2)))
		parts = append(parts, hdr)
	} else if tab.Kind == TabDoc {
		hdrText := fmt.Sprintf("[%s]   %s   (Ctrl+w fecha)", tab.Title, shortenHome(tab.DocPath))
		hdr := m.styles.OverlayHeader.Width(m.width).MaxHeight(1).Render(truncateRunes(hdrText, max(10, m.width-2)))
		parts = append(parts, hdr)
	}

	parts = append(parts, tab.Viewport.View())

	if m.showPromptBox() {
		promptStyle := m.styles.PromptBox
		if m.mode == ModeInsert {
			if m.inputTarget == TargetCmd {
				promptStyle = m.styles.PromptBoxCmd
			} else {
				promptStyle = m.styles.PromptBoxFocus
			}
		}
		promptBox := promptStyle.Width(max(10, m.width-2)).Render(m.promptIn.View())
		parts = append(parts, promptBox)
	}

	parts = append(parts, statusLine)
	if comp := m.renderCommandCompletions(); comp != "" {
		parts = append(parts, comp)
	}
	parts = append(parts, bottomBar)
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (m *AppModel) renderStatusLine() string {
	var modeStyle lipgloss.Style
	modeLabel := m.mode.String()
	switch m.mode {
	case ModeInsert:
		modeLabel = fmt.Sprintf("INSERT - %s", m.inputTarget.String())
		if m.inputTarget == TargetCmd {
			modeStyle = m.styles.ModeInsertCmd
		} else {
			modeStyle = m.styles.ModeInsert
		}
	case ModeCommand:
		modeStyle = m.styles.ModeCommand
	case ModeSearch:
		modeStyle = m.styles.ModeSearch
	case ModeConfirmDir, ModeConfirmAgentSwitch:
		modeStyle = m.styles.ModeConfirm
	default:
		modeLabel = fmt.Sprintf("NORMAL - %s", m.inputTarget.String())
		if m.inputTarget == TargetCmd {
			modeStyle = m.styles.ModeNormalCmd
		} else {
			modeStyle = m.styles.ModeNormal
		}
	}
	modeBadge := modeStyle.Render("[" + modeLabel + "]")

	tab := m.currentTab()
	spinView := ""
	if (tab.Kind == TabShell && tab.ShellRunning) || (tab.Kind == TabChat && tab.AgentBusy) {
		spinView = m.spin.View()
	}
	tabBadge := m.styles.TabBadge.Render(formatTabBadge(m.activeTab, len(m.tabs), tab, spinView))

	agentStyle := m.styles.AgentCode
	roleName := config.RoleCode
	isYolo := false
	if a := m.currentAgentConfig(); a != nil {
		roleName = a.Role
		isYolo = a.DangerouslySkipPerms
		if a.Role == config.RoleResearch {
			agentStyle = m.styles.AgentResearch
		}
	}
	agentLabel := fmt.Sprintf("%s (%s)", m.activeAgentName(), roleName)
	if isYolo {
		agentLabel += " [YOLO]"
	}
	agentBadge := agentStyle.Render(agentLabel)

	sep := m.styles.Dim.Render(" | ")

	pageBadge := m.styles.PageBadge.Render(FormatPage(m.tabPageInfo(tab)))
	right := lipgloss.JoinHorizontal(lipgloss.Center, sep, pageBadge)
	if m.vista != nil && m.vista.Enabled() {
		vLabel := "vista"
		if m.vistaLastErr != "" {
			vLabel = "vista:fallback"
		}
		vistaBadge := m.styles.VistaBadge.Render(vLabel)
		right = lipgloss.JoinHorizontal(lipgloss.Center, sep, vistaBadge, right)
	}

	// Calcula o orçamento disponível para dirBadge (preservando espaço para sub-página, streaming e título da sessão).
	var extraLeft string
	if m.agentRunning {
		extraLeft = lipgloss.JoinHorizontal(lipgloss.Center, sep, m.styles.StreamingBadge.Render(m.spin.View()+" stream"))
	}
	baseLeft := lipgloss.JoinHorizontal(lipgloss.Center, modeBadge, sep, tabBadge, sep, agentBadge)
	hasTitle := tab.Kind != TabShell && m.session != nil && m.session.Meta.HasTitle()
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
	if m.session != nil && m.session.Meta.WorkDir != "" {
		return compactPath(m.session.Meta.WorkDir, budget)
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

func (m *AppModel) renderAgentSwitchModal() string {
	innerW := min(74, max(36, m.width-8))
	fromProv := agentProvider(m.currentAgentConfig())
	targetCfg, _ := m.cfg.FindAgent(m.pendingSwitchAgent)
	toProv := agentProvider(targetCfg)

	targetLabel := m.pendingSwitchAgent
	if m.pendingSwitchModel != "" {
		targetLabel += " (" + m.pendingSwitchModel + ")"
	}
	header := m.styles.OverlayHeader.Width(innerW).Render(
		truncateRunes(fmt.Sprintf("Troca de agente: %s → %s", m.pendingSwitchFrom, targetLabel), innerW-2),
	)
	msg := lipgloss.NewStyle().Width(innerW).Render(fmt.Sprintf(
		"\nVocê está mudando de provedor (%s → %s) no meio da conversa.\nO novo teleport não vai herdar o contexto automaticamente.\n",
		fromProv, toProv,
	))

	okStyle := m.styles.PickerItem
	shareStyle := m.styles.PickerItem
	okPrefix := "  "
	sharePrefix := "  "
	if m.pendingSwitchChoice == 0 {
		okStyle = m.styles.PickerSelected
		okPrefix = "▸ "
	} else {
		shareStyle = m.styles.PickerSelected
		sharePrefix = "▸ "
	}

	optOK := okStyle.Width(innerW).Render(okPrefix + "[ OK ]  Cria novo teleport sem herdar contexto")
	optShare := shareStyle.Width(innerW).Render(sharePrefix + "[ SHARE CONTEXT ]  Compartilha contexto e abre novo teleport")
	footer := m.styles.Dim.Render("\n←/→ ou Tab alterna • Enter confirma • o=OK • s=SHARE CONTEXT • Esc cancela")

	body := lipgloss.JoinVertical(lipgloss.Left, header, msg, optOK, optShare, footer)
	return m.styles.OverlayBorder.Width(innerW + 2).Render(body)
}

func (m *AppModel) renderBottomBar() string {
	maxText := max(10, m.width-2)
	if m.mode == ModeConfirmDir {
		prompt := fmt.Sprintf("Mudar work_dir para %s? [y/n]", m.pendingWorkDir)
		return m.styles.ConfirmBar.Width(m.width).MaxHeight(1).Render(truncateRunes(prompt, maxText))
	}
	if m.mode == ModeConfirmAgentSwitch {
		prompt := fmt.Sprintf("Trocar %s → %s? [OK (o)] | [SHARE CONTEXT (s)] | Esc cancela", m.pendingSwitchFrom, m.pendingSwitchAgent)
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
