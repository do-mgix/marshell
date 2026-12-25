package renderer

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

const (
	defaultVistaMargin   = 3
	defaultVistaFontSize = 18.0
)

// PageMetrics descreve a capacidade estimada de uma única página travada do `vista`
// para uma dada geometria de viewport (width x height) e flags em static_args.
type PageMetrics struct {
	Width           int
	Height          int
	Margin          int
	ContentCols     int
	AvailRows       int
	RowsPerTextLine int
	CharsPerLine    int
	H1Rows          int
	H2Rows          int
	H3Rows          int
	IsTrueType      bool
}

// EstimatePageMetrics calcula quantas linhas lógicas e colunas cabem em uma única página
// do `vista --static --width W --height H`, respeitando --margin, --font-mode e --font-size.
func EstimatePageMetrics(width, height int, staticArgs []string) PageMetrics {
	if width < 20 {
		width = 20
	}
	if height < 3 {
		height = 3
	}

	margin := parseIntFlag(staticArgs, "margin", defaultVistaMargin)
	if margin < 0 {
		margin = 0
	}
	margin = effectiveVistaMargin(width, margin)

	contentCols := width - 2*margin
	if contentCols < 10 {
		contentCols = max(1, width)
		margin = 0
	}

	availRows := height - 2 // vista reserva 1 linha de topo + 1 linha de fundo quando height != 1
	if height == 1 {
		availRows = 1
	}
	if availRows < 1 {
		availRows = 1
	}

	fontMode := strings.ToLower(strings.TrimSpace(parseStringFlag(staticArgs, "font-mode", "cell")))
	fontName := strings.ToLower(strings.TrimSpace(parseStringFlag(staticArgs, "font", "arial")))
	fontSize := parseFloatFlag(staticArgs, "font-size", defaultVistaFontSize)
	if fontSize <= 0 {
		fontSize = defaultVistaFontSize
	}

	isTrueType := fontMode != "" && fontMode != "cell" &&
		fontName != "terminal" && fontName != "cell" && fontName != "figlet"

	if isTrueType {
		// Braille (2x4 pixels/célula) ou halfblock (1x2 pixels/célula).
		pxPerRow := 4.0
		pxPerCol := 2.0
		if fontMode == "halfblock" {
			pxPerRow = 2.0
			pxPerCol = 1.0
		}
		rowsPerLine := int(math.Ceil((fontSize * 1.25) / pxPerRow))
		if rowsPerLine < 4 {
			rowsPerLine = 4
		}
		charsPerLine := int(math.Floor(float64(contentCols)*pxPerCol / (fontSize * 0.58)))
		if charsPerLine < 8 {
			charsPerLine = 8
		}
		return PageMetrics{
			Width:           width,
			Height:          height,
			Margin:          margin,
			ContentCols:     contentCols,
			AvailRows:       availRows,
			RowsPerTextLine: rowsPerLine,
			CharsPerLine:    charsPerLine,
			H1Rows:          rowsPerLine + 2,
			H2Rows:          rowsPerLine + 1,
			H3Rows:          rowsPerLine,
			IsTrueType:      true,
		}
	}

	// Modo padrão `cell` do vista: 1 linha de texto = 1 linha de terminal.
	return PageMetrics{
		Width:           width,
		Height:          height,
		Margin:          margin,
		ContentCols:     contentCols,
		AvailRows:       availRows,
		RowsPerTextLine: 1,
		CharsPerLine:    contentCols,
		H1Rows:          7, // FIGlet H1
		H2Rows:          3, // FIGlet H2 compacto
		H3Rows:          2, // Título + linha horizontal
		IsTrueType:      false,
	}
}

// PaginateShellBuffer divide o buffer bruto completo de um comando shell em páginas Markdown
// independentes, cada uma dimensionada para caber no limite de 1 página do `vista`.
// O fatiamento é determinístico a partir do início, garantindo que a Página 1 não mude
// depois de atingir seu limite mesmo que novos chunks continuem chegando no buffer.
func PaginateShellBuffer(command, rawOutput string, width, height int, staticArgs []string) []string {
	m := EstimatePageMetrics(width, height, staticArgs)

	plain := ansi.Strip(rawOutput)
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.TrimRight(plain, "\n")
	if strings.TrimSpace(plain) == "" {
		return []string{FormatShellOutputAsMarkdown(command, "")}
	}

	rawLines := strings.Split(plain, "\n")
	cmd := strings.TrimSpace(command)
	headerCost := 0
	if cmd != "" && m.AvailRows > m.H3Rows+2 {
		// H3 ($ cmd) + linha em branco separando do bloco de código.
		headerCost = m.H3Rows + 1
	}

	var pages []string
	var curLines []string
	curRows := headerCost
	pageIdx := 0

	flushPage := func() {
		if len(curLines) == 0 {
			return
		}
		pageCmd := ""
		if pageIdx == 0 && headerCost > 0 {
			pageCmd = cmd
		}
		pages = append(pages, FormatShellOutputAsMarkdown(pageCmd, strings.Join(curLines, "\n")))
		curLines = nil
		pageIdx++
		curRows = 0
	}

	maxLineTextRows := func(avail int) int {
		n := avail / m.RowsPerTextLine
		if n < 1 {
			n = 1
		}
		return n
	}

	for _, line := range rawLines {
		segments := splitLongLine(line, m.CharsPerLine, maxLineTextRows(m.AvailRows))
		for _, seg := range segments {
			segRows := estimateTextRows(seg, m.CharsPerLine, m.RowsPerTextLine)
			if len(curLines) > 0 && curRows+segRows > m.AvailRows {
				flushPage()
			}
			curLines = append(curLines, seg)
			curRows += segRows
			if curRows >= m.AvailRows {
				flushPage()
			}
		}
	}
	flushPage()

	if len(pages) == 0 {
		return []string{FormatShellOutputAsMarkdown(command, "")}
	}
	return pages
}

// PaginateMarkdownBuffer divide um documento Markdown completo (TabDoc / TabChat) em páginas
// independentes que cabem no limite de 1 página do `vista`, preservando blocos fenced code.
func PaginateMarkdownBuffer(markdown string, width, height int, staticArgs []string) []string {
	md := strings.ReplaceAll(markdown, "\r\n", "\n")
	md = strings.TrimRight(md, "\n")
	if strings.TrimSpace(md) == "" {
		return nil
	}

	m := EstimatePageMetrics(width, height, staticArgs)
	rawLines := strings.Split(md, "\n")

	var pages []string
	var curLines []string
	curRows := 0
	inCode := false
	codeFence := ""

	flushPage := func() {
		if len(curLines) == 0 {
			return
		}
		body := strings.Join(curLines, "\n")
		if inCode && codeFence != "" {
			body += "\n" + codeFence
		}
		if strings.TrimSpace(body) != "" {
			pages = append(pages, body)
		}
		curLines = nil
		curRows = 0
		if inCode && codeFence != "" {
			curLines = append(curLines, codeFence)
		}
	}

	maxTextLinesPerPage := max(1, m.AvailRows/m.RowsPerTextLine)

	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)

		// Detecta abertura/fechamento de blocos fenced code (``` ou ~~~).
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenceChar := trimmed[0]
			fenceLen := 0
			for fenceLen < len(trimmed) && trimmed[fenceLen] == fenceChar {
				fenceLen++
			}
			fence := strings.Repeat(string(fenceChar), fenceLen)
			if !inCode {
				if len(curLines) > 0 && curRows+m.RowsPerTextLine >= m.AvailRows {
					flushPage()
				}
				inCode = true
				codeFence = fence
				curLines = append(curLines, line)
				if len(curLines) > 1 {
					curRows++ // separador de bloco no vista
				}
				continue
			} else if fenceLen >= len(codeFence) && trimmed == fence {
				curLines = append(curLines, line)
				inCode = false
				codeFence = ""
				continue
			}
		}

		if inCode {
			segments := splitLongLine(line, m.CharsPerLine, maxTextLinesPerPage)
			for _, seg := range segments {
				cost := estimateTextRows(seg, m.CharsPerLine, m.RowsPerTextLine)
				if len(curLines) > 1 && curRows+cost > m.AvailRows {
					flushPage()
				}
				curLines = append(curLines, seg)
				curRows += cost
			}
			continue
		}

		if trimmed == "" {
			if len(curLines) == 0 {
				continue // evita linhas em branco no topo de uma nova página
			}
			if curRows+1 > m.AvailRows {
				flushPage()
				continue
			}
			curLines = append(curLines, "")
			curRows++
			continue
		}

		// Cabeçalhos Markdown (#, ##, ###)
		if strings.HasPrefix(trimmed, "#") {
			cost := estimateHeadingRows(trimmed, m)
			if len(curLines) > 0 && curRows+cost > m.AvailRows {
				flushPage()
			}
			curLines = append(curLines, line)
			curRows += cost
			continue
		}

		// Parágrafos, listas, citações e texto normal
		segments := splitLongLine(line, m.CharsPerLine, maxTextLinesPerPage)
		for _, seg := range segments {
			cost := estimateTextRows(seg, m.CharsPerLine, m.RowsPerTextLine)
			if len(curLines) > 0 && curRows+cost > m.AvailRows {
				flushPage()
			}
			curLines = append(curLines, seg)
			curRows += cost
		}
	}
	// Fecha código pendente apenas se havia conteúdo além da cerca reaberta.
	if inCode && len(curLines) == 1 && strings.TrimSpace(curLines[0]) == codeFence {
		curLines = nil
	}
	inCode = false
	flushPage()

	if len(pages) == 0 {
		return []string{md}
	}
	return pages
}

func estimateHeadingRows(trimmed string, m PageMetrics) int {
	switch {
	case strings.HasPrefix(trimmed, "### "):
		return m.H3Rows + 1
	case strings.HasPrefix(trimmed, "## "):
		return m.H2Rows + 1
	case strings.HasPrefix(trimmed, "# "):
		return m.H1Rows + 1
	default:
		return estimateTextRows(trimmed, m.CharsPerLine, m.RowsPerTextLine)
	}
}

func estimateTextRows(line string, charsPerLine, rowsPerTextLine int) int {
	if charsPerLine < 1 {
		charsPerLine = 1
	}
	if rowsPerTextLine < 1 {
		rowsPerTextLine = 1
	}
	n := utf8.RuneCountInString(line)
	if n == 0 {
		return rowsPerTextLine
	}
	wrapped := (n + charsPerLine - 1) / charsPerLine
	if wrapped < 1 {
		wrapped = 1
	}
	return wrapped * rowsPerTextLine
}

// splitLongLine divide uma única linha muito extensa em pedaços que caibam em maxWrappedLines
// de uma página, preferindo quebrar em espaços quando possível.
func splitLongLine(line string, charsPerLine, maxWrappedLines int) []string {
	if charsPerLine < 1 {
		charsPerLine = 1
	}
	if maxWrappedLines < 1 {
		maxWrappedLines = 1
	}
	maxRunes := charsPerLine * maxWrappedLines
	runes := []rune(line)
	if len(runes) <= maxRunes {
		return []string{line}
	}

	var out []string
	for len(runes) > maxRunes {
		cut := maxRunes
		// Tenta recuar até um espaço próximo (até 25% do chunk) para não cortar palavra no meio.
		minCut := max(1, maxRunes-(maxRunes/4))
		for i := cut; i >= minCut; i-- {
			if runes[i-1] == ' ' || runes[i-1] == '\t' {
				cut = i
				break
			}
		}
		out = append(out, strings.TrimRight(string(runes[:cut]), " \t"))
		runes = runes[cut:]
		for len(runes) > 0 && runes[0] == ' ' {
			runes = runes[1:]
		}
	}
	if len(runes) > 0 {
		out = append(out, string(runes))
	}
	return out
}

func effectiveVistaMargin(width, requested int) int {
	if requested < 0 {
		requested = 0
	}
	if width < 12 {
		return 0
	}
	minContent := 20
	if width < minContent {
		minContent = width
	}
	maxMargin := (width - minContent) / 2
	if maxMargin < 0 {
		maxMargin = 0
	}
	if requested > maxMargin {
		return maxMargin
	}
	return requested
}

func parseStringFlag(args []string, name, fallback string) string {
	single := "-" + name
	double := "--" + name
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == single || a == double) && i+1 < len(args) {
			return args[i+1]
		}
		if strings.HasPrefix(a, single+"=") {
			return strings.TrimPrefix(a, single+"=")
		}
		if strings.HasPrefix(a, double+"=") {
			return strings.TrimPrefix(a, double+"=")
		}
	}
	return fallback
}

func parseIntFlag(args []string, name string, fallback int) int {
	raw := parseStringFlag(args, name, "")
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func parseFloatFlag(args []string, name string, fallback float64) float64 {
	raw := parseStringFlag(args, name, "")
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fallback
	}
	return v
}
