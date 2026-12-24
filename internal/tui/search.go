package tui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// FindMatchingLines retorna os índices (0-based) das linhas que contêm query (case-insensitive),
// ignorando sequências ANSI.
func FindMatchingLines(content, query string) []int {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return nil
	}
	lines := strings.Split(content, "\n")
	var matches []int
	for i, line := range lines {
		plain := strings.ToLower(ansi.Strip(line))
		if strings.Contains(plain, query) {
			matches = append(matches, i)
		}
	}
	return matches
}
