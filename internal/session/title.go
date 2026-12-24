package session

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// DefaultMaxTitleRunes define o comprimento máximo padrão do título resumido de uma sessão.
const DefaultMaxTitleRunes = 60

var (
	dispatchHeaderRe  = regexp.MustCompile(`^\[dispatch\s*->\s*[^\]|]+\|\s*spec:\s*([^\]]+)\]`)
	dispatchBoilerRe  = regexp.MustCompile(`(?i)^execute o plano/spec descrito em\s+`)
	mdHeadingPrefixRe = regexp.MustCompile(`^#{1,6}\s+`)
	mdQuotePrefixRe   = regexp.MustCompile(`^>\s*`)
	mdListPrefixRe    = regexp.MustCompile(`^(?:[-*+]|(?:\d+[.)]))\s+`)
	mdImageRe         = regexp.MustCompile(`!\[([^\]]*)\]\([^)]+\)`)
	mdLinkRe          = regexp.MustCompile(`\[([^\]]+)\]\([^)]+\)`)
	mdBoldItalicRe    = regexp.MustCompile(`(\*\*\*|\*\*|__|~~)`)
	hrLineRe          = regexp.MustCompile(`^[-*_=\s]{3,}$`)
	multiSpaceRe      = regexp.MustCompile(`\s+`)

	greetingPrefixes = []string{
		"olá", "ola", "oi", "bom dia", "boa tarde", "boa noite",
		"e aí", "e ai", "fala", "opa",
		"hello", "hi", "hey",
	}
	courtesyPrefixes = []string{
		"por favor", "pfv", "pfvr", "please", "pls",
	}
)

// SummarizePrompt gera um título curto e legível a partir do prompt inicial de uma sessão.
func SummarizePrompt(prompt string) string {
	text := strings.ReplaceAll(prompt, "\r\n", "\n")
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}

	if title, ok := summarizeDispatchPrompt(text); ok {
		return title
	}

	candidate := extractPrimarySnippet(text)
	if candidate == "" {
		return ""
	}

	candidate = stripLeadIns(candidate)
	candidate = extractFirstSentence(candidate, DefaultMaxTitleRunes)
	candidate = trimTrailingPunctuation(candidate)
	candidate = capitalizeFirst(candidate)
	return truncateTitle(candidate, DefaultMaxTitleRunes)
}

// NormalizeTitle limpa quebras de linha, espaços extras e aplica limite de tamanho
// para títulos definidos manualmente pelo usuário.
func NormalizeTitle(title string) string {
	clean := multiSpaceRe.ReplaceAllString(strings.TrimSpace(title), " ")
	if clean == "" {
		return ""
	}
	return truncateTitle(clean, DefaultMaxTitleRunes)
}

func summarizeDispatchPrompt(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		return "", false
	}
	m := dispatchHeaderRe.FindStringSubmatch(strings.TrimSpace(lines[0]))
	if len(m) < 2 {
		return "", false
	}

	specName := filepath.Base(strings.TrimSpace(m[1]))
	bodyLines := lines[1:]

	// Se houver separador "---" do payload padrão do :dispatch, usa o conteúdo do spec após ele.
	for i, l := range bodyLines {
		if strings.TrimSpace(l) == "---" {
			bodyLines = bodyLines[i+1:]
			break
		}
	}

	// Prioriza o primeiro heading Markdown ou primeira linha útil do spec.
	inCode := false
	for _, raw := range bodyLines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if inCode || trimmed == "" || hrLineRe.MatchString(trimmed) || dispatchBoilerRe.MatchString(trimmed) {
			continue
		}
		cleaned := cleanMarkdownLine(trimmed)
		if cleaned != "" {
			cleaned = capitalizeFirst(trimTrailingPunctuation(cleaned))
			return truncateTitle("Dispatch: "+cleaned, DefaultMaxTitleRunes), true
		}
	}

	if specName != "" && specName != "." && specName != string(filepath.Separator) {
		return truncateTitle("Dispatch: "+specName, DefaultMaxTitleRunes), true
	}
	return "Dispatch", true
}

func extractPrimarySnippet(text string) string {
	lines := strings.Split(text, "\n")
	var paragraph []string
	var codeFallback string
	inCode := false

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			if len(paragraph) > 0 {
				break
			}
			continue
		}
		if inCode {
			if codeFallback == "" && trimmed != "" {
				codeFallback = trimmed
			}
			continue
		}
		if trimmed == "" || hrLineRe.MatchString(trimmed) {
			if len(paragraph) > 0 {
				break
			}
			continue
		}

		isHeading := mdHeadingPrefixRe.MatchString(trimmed)
		cleaned := cleanMarkdownLine(trimmed)
		if cleaned == "" {
			continue
		}
		paragraph = append(paragraph, cleaned)
		// Headings por si só já representam bem o assunto do prompt.
		if isHeading {
			break
		}
		// Evita acumular texto excessivo além do primeiro parágrafo relevante.
		if len([]rune(strings.Join(paragraph, " "))) >= DefaultMaxTitleRunes*2 {
			break
		}
	}

	if len(paragraph) > 0 {
		return multiSpaceRe.ReplaceAllString(strings.Join(paragraph, " "), " ")
	}
	if codeFallback != "" {
		return multiSpaceRe.ReplaceAllString(strings.TrimSpace(codeFallback), " ")
	}
	return ""
}

func cleanMarkdownLine(line string) string {
	s := strings.TrimSpace(line)
	for {
		prev := s
		s = mdQuotePrefixRe.ReplaceAllString(s, "")
		s = mdHeadingPrefixRe.ReplaceAllString(s, "")
		s = mdListPrefixRe.ReplaceAllString(s, "")
		s = strings.TrimSpace(s)
		if s == prev {
			break
		}
	}
	s = mdImageRe.ReplaceAllString(s, "$1")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdBoldItalicRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "`", "")
	s = multiSpaceRe.ReplaceAllString(strings.TrimSpace(s), " ")
	return s
}

func stripLeadIns(s string) string {
	cur := strings.TrimSpace(s)
	// Aplica até duas passagens para casos como "Olá! Por favor, faça X".
	for pass := 0; pass < 2; pass++ {
		next := stripPrefixList(cur, greetingPrefixes)
		next = stripPrefixList(next, courtesyPrefixes)
		if next == cur {
			break
		}
		cur = next
	}
	return cur
}

func stripPrefixList(s string, prefixes []string) string {
	sRunes := []rune(s)
	for _, p := range prefixes {
		pRunes := []rune(p)
		if len(sRunes) <= len(pRunes) {
			continue
		}
		if !strings.EqualFold(string(sRunes[:len(pRunes)]), p) {
			continue
		}
		r := sRunes[len(pRunes)]
		if r != ' ' && r != ',' && r != '!' && r != '.' && r != ':' && r != '-' {
			continue
		}
		trimmed := strings.TrimLeft(string(sRunes[len(pRunes):]), " ,!.:;-")
		if len([]rune(trimmed)) >= 6 {
			return trimmed
		}
	}
	return s
}

func extractFirstSentence(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		// Mesmo quando curto, se houver uma segunda frase separada após pontuação forte,
		// mantém o título conciso apenas se a primeira frase for suficientemente informativa.
		if idx := findSentenceBoundary(runes); idx >= 15 {
			return strings.TrimSpace(string(runes[:idx+1]))
		}
		return s
	}

	if idx := findSentenceBoundary(runes); idx >= 15 && idx+1 <= maxRunes {
		return strings.TrimSpace(string(runes[:idx+1]))
	}
	return s
}

func findSentenceBoundary(runes []rune) int {
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		if ch != '.' && ch != '!' && ch != '?' {
			continue
		}
		// Ignora pontos internos em extensões (main.go), versões (v1.2) ou URLs.
		if ch == '.' && i+1 < len(runes) && !unicode.IsSpace(runes[i+1]) {
			continue
		}
		if i+1 == len(runes) || unicode.IsSpace(runes[i+1]) {
			return i
		}
	}
	return -1
}

func trimTrailingPunctuation(s string) string {
	s = strings.TrimSpace(s)
	// Preserva '?' (perguntas ficam mais naturais), mas remove '.', ':', ';', ',', '-' finais.
	return strings.TrimRight(s, " .,:;-")
}

func capitalizeFirst(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) == 0 {
		return ""
	}
	if unicode.IsLower(runes[0]) {
		runes[0] = unicode.ToUpper(runes[0])
	}
	return string(runes)
}

func truncateTitle(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	runes := []rune(s)
	if maxRunes <= 0 || len(runes) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}

	limit := maxRunes - 1
	cut := limit
	minWordCut := (limit * 6) / 10
	for i := limit; i >= minWordCut; i-- {
		if unicode.IsSpace(runes[i]) {
			cut = i
			break
		}
	}

	trimmed := strings.TrimRight(string(runes[:cut]), " ,;:-/(")
	if trimmed == "" {
		trimmed = string(runes[:limit])
	}
	return trimmed + "…"
}
