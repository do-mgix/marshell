package tui

import (
	"context"
	"fmt"
	"strings"

	"marshell/internal/shell"

	"github.com/charmbracelet/bubbles/viewport"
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
	ShellCmd      string
	ShellDir      string
	ShellBuf      strings.Builder
	ShellRunning  bool
	ShellRunID    int
	ShellCh       <-chan shell.Chunk
	ShellCancel   context.CancelFunc
	ShellExitInfo string

	// Estado de documentos (:view / :help)
	DocPath  string
	DocRawMD string
}

func newEmptyTab(id, width, height int) *Tab {
	vp := viewport.New(max(10, width), max(3, height))
	vp.SetContent("")
	return &Tab{
		ID:         id,
		Kind:       TabEmpty,
		Title:      "vazio",
		Viewport:   vp,
		AutoScroll: true,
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
