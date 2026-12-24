package tui

import (
	"strings"

	"github.com/charmbracelet/glamour"
)

// MarkdownRenderer encapsula o glamour.TermRenderer com cache por largura
// e tema fixo escuro (evitando consultas OSC ao terminal que conflitam com Bubble Tea).
type MarkdownRenderer struct {
	width    int
	renderer *glamour.TermRenderer
}

func NewMarkdownRenderer(width int) *MarkdownRenderer {
	r := &MarkdownRenderer{}
	r.SetWidth(width)
	return r
}

func (m *MarkdownRenderer) SetWidth(width int) {
	if width < 20 {
		width = 20
	}
	if m.renderer != nil && m.width == width {
		return
	}
	tr, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle("dark"),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return
	}
	m.width = width
	m.renderer = tr
}

func (m *MarkdownRenderer) Render(md string) string {
	if strings.TrimSpace(md) == "" {
		return ""
	}
	if m.renderer == nil {
		m.SetWidth(80)
	}
	if m.renderer == nil {
		return md
	}
	out, err := m.renderer.Render(md)
	if err != nil {
		return md
	}
	return strings.TrimRight(out, "\n")
}
