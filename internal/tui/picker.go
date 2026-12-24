package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/sahilm/fuzzy"
)

// PickerItem representa uma entrada selecionável no picker fuzzy estilo Telescope.
type PickerItem struct {
	Label  string // texto pesquisável principal
	Value  string // valor retornado ao selecionar
	Tag    string // rótulo curto (ex: fav, recent, sub, research, code)
	Detail string // metadado auxiliar exibido à direita
}

type pickerSource []PickerItem

func (p pickerSource) String(i int) string {
	return p[i].Label + " " + p[i].Tag + " " + p[i].Detail
}

func (p pickerSource) Len() int {
	return len(p)
}

// PickerModel implementa um picker fuzzy reutilizável para :dir, :agent, :dispatch e :view.
type PickerModel struct {
	Title    string
	Input    textinput.Model
	All      []PickerItem
	Filtered []PickerItem
	Cursor   int
	Scroll   int
}

func NewPickerModel() PickerModel {
	in := textinput.New()
	in.Prompt = " "
	in.Placeholder = "Digite para filtrar (Enter seleciona, Esc fecha)..."
	in.CharLimit = 256
	return PickerModel{Input: in}
}

func (p *PickerModel) Open(title string, items []PickerItem) tea.Cmd {
	p.Title = title
	p.All = items
	p.Input.SetValue("")
	p.Input.Focus()
	p.Cursor = 0
	p.Scroll = 0
	p.applyFilter()
	return textinput.Blink
}

func (p *PickerModel) Close() {
	p.Input.Blur()
	p.Input.SetValue("")
	p.All = nil
	p.Filtered = nil
	p.Cursor = 0
	p.Scroll = 0
}

func (p *PickerModel) applyFilter() {
	q := strings.TrimSpace(p.Input.Value())
	if q == "" {
		p.Filtered = append([]PickerItem(nil), p.All...)
	} else {
		matches := fuzzy.FindFrom(q, pickerSource(p.All))
		p.Filtered = make([]PickerItem, 0, len(matches))
		for _, m := range matches {
			p.Filtered = append(p.Filtered, p.All[m.Index])
		}
	}
	if p.Cursor >= len(p.Filtered) {
		p.Cursor = max(0, len(p.Filtered)-1)
	}
	if p.Scroll > p.Cursor {
		p.Scroll = p.Cursor
	}
}

// Update processa teclas no picker e retorna (itemSelecionado, confirmado, cancelado, cmd).
func (p *PickerModel) Update(msg tea.KeyMsg) (PickerItem, bool, bool, tea.Cmd) {
	switch msg.String() {
	case "esc":
		return PickerItem{}, false, true, nil
	case "enter":
		if len(p.Filtered) > 0 && p.Cursor >= 0 && p.Cursor < len(p.Filtered) {
			return p.Filtered[p.Cursor], true, false, nil
		}
		return PickerItem{}, false, true, nil
	case "down", "ctrl+j", "ctrl+n":
		if len(p.Filtered) > 0 && p.Cursor < len(p.Filtered)-1 {
			p.Cursor++
		}
		return PickerItem{}, false, false, nil
	case "up", "ctrl+k", "ctrl+p":
		if p.Cursor > 0 {
			p.Cursor--
		}
		return PickerItem{}, false, false, nil
	}

	var cmd tea.Cmd
	p.Input, cmd = p.Input.Update(msg)
	p.applyFilter()
	return PickerItem{}, false, false, cmd
}

func (p *PickerModel) View(width, height int, styles Styles) string {
	innerW := max(24, width-6)
	maxItems := max(3, height-7)

	if p.Cursor < p.Scroll {
		p.Scroll = p.Cursor
	}
	if p.Cursor >= p.Scroll+maxItems {
		p.Scroll = p.Cursor - maxItems + 1
	}

	header := styles.OverlayHeader.Width(innerW).Render(
		fmt.Sprintf("%s  (%d/%d)", p.Title, len(p.Filtered), len(p.All)),
	)

	p.Input.Width = max(10, innerW-4)
	inputRow := styles.CommandBar.Width(innerW).Render(p.Input.View())

	var rows []string
	if len(p.Filtered) == 0 {
		rows = append(rows, styles.Dim.Render("  (nenhum resultado)"))
	} else {
		end := min(len(p.Filtered), p.Scroll+maxItems)
		for i := p.Scroll; i < end; i++ {
			item := p.Filtered[i]
			prefix := "  "
			if i == p.Cursor {
				prefix = "▸ "
			}
			tag := ""
			if item.Tag != "" {
				tag = fmt.Sprintf("[%s] ", item.Tag)
			}
			line := prefix + tag + item.Label
			if item.Detail != "" {
				line += "  " + item.Detail
			}
			if len(line) > innerW {
				line = line[:max(0, innerW-1)] + "…"
			}
			if i == p.Cursor {
				rows = append(rows, styles.PickerSelected.Width(innerW).Render(line))
			} else {
				rows = append(rows, styles.PickerItem.Width(innerW).Render(line))
			}
		}
	}

	footer := styles.Dim.Render("↑/↓ ou Ctrl+j/k navega • Enter seleciona • Esc fecha")
	body := lipgloss.JoinVertical(lipgloss.Left, header, inputRow, strings.Join(rows, "\n"), footer)
	return styles.OverlayBorder.Width(innerW + 2).Render(body)
}
