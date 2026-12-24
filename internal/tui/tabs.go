package tui

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"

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

// parseCtrlDigitFromMsg detecta Ctrl+1..Ctrl+9 vindos tanto de tea.KeyMsg quanto de
// sequências CSI u (\x1b[49;5u..\x1b[57;5u) ou xterm modifyOtherKeys (\x1b[27;5;49~..\x1b[27;5;57~),
// que o bubbletea v1.3 entrega como unknownCSISequenceMsg ([]byte).
func parseCtrlDigitFromMsg(msg tea.Msg) (int, bool) {
	if km, ok := msg.(tea.KeyMsg); ok {
		return parseTabJumpKey(km.String(), false)
	}
	rv := reflect.ValueOf(msg)
	if !rv.IsValid() || rv.Kind() != reflect.Slice || rv.Type().Elem().Kind() != reflect.Uint8 {
		return 0, false
	}
	raw := make([]byte, rv.Len())
	for i := 0; i < rv.Len(); i++ {
		raw[i] = byte(rv.Index(i).Uint())
	}
	return parseCSICtrlDigit(raw)
}

func parseTabJumpKey(key string, allowBareDigits bool) (int, bool) {
	if len(key) == 6 && strings.HasPrefix(key, "ctrl+") && key[5] >= '1' && key[5] <= '9' {
		return int(key[5] - '0'), true
	}
	if len(key) == 5 && strings.HasPrefix(key, "alt+") && key[4] >= '1' && key[4] <= '9' {
		return int(key[4] - '0'), true
	}
	if allowBareDigits && len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		return int(key[0] - '0'), true
	}
	return 0, false
}

func parseCSICtrlDigit(seq []byte) (int, bool) {
	if len(seq) < 6 || seq[0] != 0x1b || seq[1] != '[' {
		return 0, false
	}
	last := seq[len(seq)-1]
	body := string(seq[2 : len(seq)-1])
	parts := strings.Split(body, ";")

	// CSI u / Kitty: \x1b[<codepoint>;<modifier>u  (ex: \x1b[49;5u -> Ctrl+1)
	if last == 'u' && len(parts) >= 2 {
		codeStr := strings.SplitN(parts[0], ":", 2)[0]
		modStr := strings.SplitN(parts[1], ":", 2)[0]
		code, err1 := strconv.Atoi(codeStr)
		mod, err2 := strconv.Atoi(modStr)
		if err1 == nil && err2 == nil && code >= '1' && code <= '9' && isCtrlModifier(mod) {
			return code - '0', true
		}
	}

	// xterm modifyOtherKeys: \x1b[27;<modifier>;<codepoint>~  (ex: \x1b[27;5;49~ -> Ctrl+1)
	if last == '~' && len(parts) == 3 && parts[0] == "27" {
		mod, err1 := strconv.Atoi(parts[1])
		code, err2 := strconv.Atoi(parts[2])
		if err1 == nil && err2 == nil && code >= '1' && code <= '9' && isCtrlModifier(mod) {
			return code - '0', true
		}
	}

	return 0, false
}

// Em xterm/CSI u, o campo modifier é 1 + bitmask (Shift=1, Alt=2, Ctrl=4).
// Logo Ctrl puro = 5 (bit 4 ativo em modifier-1).
func isCtrlModifier(mod int) bool {
	if mod <= 1 {
		return false
	}
	return ((mod - 1) & 4) != 0
}
