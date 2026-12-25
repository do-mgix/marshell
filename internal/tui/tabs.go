package tui

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"marshell/internal/agent"
	"marshell/internal/shell"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
)

// TabKind identifica o tipo de conteúdo exibido em uma sub-página (aba).
type TabKind int

const (
	TabEmpty TabKind = iota
	TabChat
	TabShell
	TabDoc
)

// Tab representa uma sub-página independente (vazia, chat, comando :! ou documento :view/:help).
type Tab struct {
	ID         int
	Kind       TabKind
	Title      string
	Viewport   viewport.Model
	AutoScroll bool
	RawContent string

	// Estado de comandos :!cmd executando (ou já encerrados) nesta sub-página
	ShellCmd             string
	ShellDir             string
	ShellBuf             strings.Builder
	ShellRunning         bool
	ShellRunID           int
	ShellCh              <-chan shell.Chunk
	ShellCancel          context.CancelFunc
	ShellExitInfo        string
	ShellLastVistaRender time.Time

	// Estado de agente de pesquisa persistente rodando em segundo plano nesta sub-página
	AgentProc           *agent.PersistentSession
	AgentProcRunID      int
	AgentProcName       string
	AgentConversationID string
	AgentBusy           bool

	// Estado de documentos (:view / :help)
	DocPath  string
	DocRawMD string

	// Paginação lazy por buffer para o renderizador vista (renderiza apenas 1 página por vez)
	VistaPages        []string
	VistaPageIdx      int
	VistaRenderedPage int
	VistaRenderedSrc  string
	VistaPageW        int
	VistaPageH        int
	VistaLazyActive   bool
}

func (t *Tab) clearVistaLazy() {
	if t == nil {
		return
	}
	t.VistaPages = nil
	t.VistaPageIdx = 0
	t.VistaRenderedPage = -1
	t.VistaRenderedSrc = ""
	t.VistaPageW = 0
	t.VistaPageH = 0
	t.VistaLazyActive = false
}

func newEmptyTab(id, width, height int) *Tab {
	vp := viewport.New(max(10, width), max(3, height))
	vp.SetContent("")
	return &Tab{
		ID:                id,
		Kind:              TabEmpty,
		Title:             "vazio",
		Viewport:          vp,
		AutoScroll:        true,
		VistaRenderedPage: -1,
	}
}

func (t *Tab) displayName() string {
	switch t.Kind {
	case TabShell:
		if strings.TrimSpace(t.ShellCmd) != "" {
			return truncateRunes(t.ShellCmd, 24)
		}
		return "cmd"
	case TabChat:
		if strings.TrimSpace(t.AgentProcName) != "" {
			return truncateRunes(t.AgentProcName, 24)
		}
		if strings.TrimSpace(t.Title) != "" {
			return truncateRunes(t.Title, 24)
		}
		return "chat"
	case TabDoc:
		if strings.TrimSpace(t.Title) != "" {
			return truncateRunes(t.Title, 24)
		}
		return "doc"
	default:
		return "vazio"
	}
}

func (t *Tab) hasHeader() bool {
	return t != nil && (t.Kind == TabShell || t.Kind == TabDoc)
}

// formatTabBadge retorna a etiqueta no formato "1/1 - [cmd]".
func formatTabBadge(idx, total int, tab *Tab, spinView string) string {
	name := "vazio"
	runningPrefix := ""
	if tab != nil {
		name = tab.displayName()
		if tab.Kind == TabShell && tab.ShellRunning && spinView != "" {
			runningPrefix = spinView + " "
		} else if tab.Kind == TabChat && tab.AgentProc != nil && tab.AgentProc.Alive() {
			if tab.AgentBusy && spinView != "" {
				runningPrefix = spinView + " "
			} else {
				runningPrefix = "● "
			}
		}
	}
	return fmt.Sprintf("%d/%d - [%s%s]", idx+1, max(1, total), runningPrefix, name)
}

// parseAltDigitKey reconhece exclusivamente Alt+1..Alt+9 para navegação entre sub-páginas.
func parseAltDigitKey(key string) (int, bool) {
	if len(key) == 5 && strings.HasPrefix(key, "alt+") && key[4] >= '1' && key[4] <= '9' {
		return int(key[4] - '0'), true
	}
	return 0, false
}

// isToggleTargetKey reconhece Left/Right Alt+w para ciclar entre CMD e AGENT.
func isToggleTargetKey(msg tea.KeyMsg) bool {
	s := strings.ToLower(msg.String())
	return s == "alt+w"
}

// isCSIToggleTargetMsg detecta Alt+w enviado via CSI u (\x1b[119;3u / \x1b[87;3u) ou
// xterm modifyOtherKeys (\x1b[27;3;119~ / \x1b[27;3;87~) em terminais que usam protocolos estendidos.
func isCSIToggleTargetMsg(msg tea.Msg) bool {
	rv := reflect.ValueOf(msg)
	if !rv.IsValid() || rv.Kind() != reflect.Slice || rv.Type().Elem().Kind() != reflect.Uint8 {
		return false
	}
	seq := make([]byte, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		seq[i] = byte(rv.Index(i).Uint())
	}
	if len(seq) < 6 || seq[0] != 0x1b || seq[1] != '[' {
		return false
	}
	last := seq[len(seq)-1]
	parts := strings.Split(string(seq[2:len(seq)-1]), ";")
	isW := func(code int) bool { return code == 'w' || code == 'W' }
	isAltMod := func(mod int) bool { return mod > 1 && ((mod-1)&2) != 0 }

	if last == 'u' && len(parts) >= 2 {
		code, err1 := strconv.Atoi(strings.SplitN(parts[0], ":", 2)[0])
		mod, err2 := strconv.Atoi(strings.SplitN(parts[1], ":", 2)[0])
		return err1 == nil && err2 == nil && isW(code) && isAltMod(mod)
	}
	if last == '~' && len(parts) == 3 && parts[0] == "27" {
		mod, err1 := strconv.Atoi(parts[1])
		code, err2 := strconv.Atoi(parts[2])
		return err1 == nil && err2 == nil && isW(code) && isAltMod(mod)
	}
	return false
}
