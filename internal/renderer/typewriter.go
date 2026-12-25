package renderer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// CountVisibleNonSpace conta quantos caracteres visíveis não-espaço existem
// em um texto ANSI (ignorando sequências CSI `\x1b[...m`).
func CountVisibleNonSpace(ansiText string) int {
	count := 0
	for i := 0; i < len(ansiText); {
		if ansiText[i] == 0x1b && i+1 < len(ansiText) && ansiText[i+1] == '[' {
			i = skipCSISequence(ansiText, i)
			continue
		}
		r, sz := utf8.DecodeRuneInString(ansiText[i:])
		if sz == 0 {
			break
		}
		if r != '\n' && r != '\r' && !unicode.IsSpace(r) {
			count++
		}
		i += sz
	}
	return count
}

// TypewriterSlice revela exatamente `visibleLimit` caracteres visíveis não-espaço
// de um frame ANSI renderizado pelo `vista --static`, substituindo os caracteres
// ainda não revelados por espaços simples para preservar a geometria, as cores de fundo
// TrueColor e sem nunca partir uma sequência de escape ANSI ao meio.
func TypewriterSlice(ansiText string, visibleLimit int) string {
	if visibleLimit < 0 {
		visibleLimit = 0
	}
	var sb strings.Builder
	sb.Grow(len(ansiText))

	revealed := 0
	for i := 0; i < len(ansiText); {
		if ansiText[i] == 0x1b && i+1 < len(ansiText) && ansiText[i+1] == '[' {
			next := skipCSISequence(ansiText, i)
			sb.WriteString(ansiText[i:next])
			i = next
			continue
		}
		r, sz := utf8.DecodeRuneInString(ansiText[i:])
		if sz == 0 {
			break
		}
		if r == '\n' || r == '\r' || unicode.IsSpace(r) {
			sb.WriteString(ansiText[i : i+sz])
		} else if revealed < visibleLimit {
			sb.WriteString(ansiText[i : i+sz])
			revealed++
		} else {
			sb.WriteByte(' ')
		}
		i += sz
	}
	return sb.String()
}

func skipCSISequence(s string, start int) int {
	i := start + 2
	for i < len(s) {
		b := s[i]
		i++
		if b >= 0x40 && b <= 0x7e {
			break
		}
	}
	return i
}
