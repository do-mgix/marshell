package tui

import (
	"fmt"

	"github.com/charmbracelet/bubbles/viewport"
)

// PageInfo representa a paginação atual (1-indexada) de um viewport.
type PageInfo struct {
	Current int
	Total   int
}

// CalcPagination calcula a página atual e o total de páginas com base no total de linhas,
// na altura visível do viewport e no deslocamento vertical atual (yOffset).
func CalcPagination(totalLines, viewportHeight, yOffset int) PageInfo {
	if viewportHeight <= 0 || totalLines <= 0 {
		return PageInfo{Current: 1, Total: 1}
	}

	totalPages := (totalLines + viewportHeight - 1) / viewportHeight
	if totalPages < 1 {
		totalPages = 1
	}

	maxOffset := totalLines - viewportHeight
	if maxOffset <= 0 || totalPages == 1 {
		return PageInfo{Current: 1, Total: 1}
	}

	if yOffset < 0 {
		yOffset = 0
	}
	if yOffset >= maxOffset {
		return PageInfo{Current: totalPages, Total: totalPages}
	}

	current := (yOffset / viewportHeight) + 1
	if current < 1 {
		current = 1
	}
	if current > totalPages {
		current = totalPages
	}
	return PageInfo{Current: current, Total: totalPages}
}

// ViewportPage calcula a paginação de um viewport.Model do Bubbles.
func ViewportPage(vp viewport.Model) PageInfo {
	return CalcPagination(vp.TotalLineCount(), vp.Height, vp.YOffset)
}

// FormatPage formata o indicador exato exigido na statusline: "Página X/Y".
func FormatPage(p PageInfo) string {
	return fmt.Sprintf("Página %d/%d", p.Current, p.Total)
}
