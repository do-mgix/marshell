package shell

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type historyFormat int

const (
	formatBash historyFormat = iota
	formatZsh
	formatFish
)

// ResolveHistoryPath determina o arquivo de histórico do terminal atual,
// respeitando $HISTFILE e fazendo fallback conforme $SHELL (~/.bash_history,
// ~/.zsh_history ou ~/.local/share/fish/fish_history).
func ResolveHistoryPath() string {
	if hf := strings.TrimSpace(os.Getenv("HISTFILE")); hf != "" {
		return expandHome(hf)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	shellName := strings.ToLower(filepath.Base(strings.TrimSpace(os.Getenv("SHELL"))))
	switch shellName {
	case "zsh":
		return filepath.Join(home, ".zsh_history")
	case "fish":
		if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
			return filepath.Join(xdg, "fish", "fish_history")
		}
		return filepath.Join(home, ".local", "share", "fish", "fish_history")
	default:
		return filepath.Join(home, ".bash_history")
	}
}

func detectHistoryFormat(path string) historyFormat {
	base := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(base, "zsh"):
		return formatZsh
	case strings.Contains(base, "fish"):
		return formatFish
	default:
		return formatBash
	}
}

// LoadHistory carrega os comandos do arquivo de histórico do terminal em ordem
// cronológica (do mais antigo para o mais recente), removendo duplicatas adjacentes.
func LoadHistory(path string) ([]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	format := detectHistoryFormat(path)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var entries []string
	var zshPending strings.Builder
	inZshMultiline := false

	appendClean := func(cmd string) {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			return
		}
		if len(entries) > 0 && entries[len(entries)-1] == cmd {
			return
		}
		entries = append(entries, cmd)
	}

	for scanner.Scan() {
		line := scanner.Text()
		switch format {
		case formatFish:
			if strings.HasPrefix(line, "- cmd: ") {
				raw := strings.TrimPrefix(line, "- cmd: ")
				appendClean(unescapeFishCmd(raw))
			}

		case formatZsh:
			if inZshMultiline {
				if strings.HasSuffix(line, `\`) {
					zshPending.WriteString(strings.TrimSuffix(line, `\`))
					zshPending.WriteByte('\n')
					continue
				}
				zshPending.WriteString(line)
				appendClean(zshPending.String())
				zshPending.Reset()
				inZshMultiline = false
				continue
			}
			cmd := parseZshHistoryLine(line)
			if strings.HasSuffix(cmd, `\`) {
				zshPending.WriteString(strings.TrimSuffix(cmd, `\`))
				zshPending.WriteByte('\n')
				inZshMultiline = true
				continue
			}
			appendClean(cmd)

		default: // formatBash
			// Ignora timestamps do bash (#1700000000) gerados com HISTTIMEFORMAT.
			if isBashTimestampLine(line) {
				continue
			}
			appendClean(line)
		}
	}

	if inZshMultiline && zshPending.Len() > 0 {
		appendClean(zshPending.String())
	}
	if err := scanner.Err(); err != nil {
		return entries, err
	}
	return entries, nil
}

// AppendHistory grava um comando executado via :! no arquivo de histórico do terminal,
// respeitando o formato do shell (bash/zsh/fish), ignorespace e evitando duplicata consecutiva.
func AppendHistory(path, command string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	// Respeita convenção ignorespace do bash/zsh (comandos com espaço inicial não são gravados).
	if strings.HasPrefix(command, " ") || strings.HasPrefix(command, "\t") {
		return nil
	}
	clean := strings.TrimSpace(command)
	if clean == "" {
		return nil
	}
	// Normaliza quebras de linha para evitar corromper o formato do arquivo de histórico.
	clean = strings.ReplaceAll(clean, "\r\n", " ")
	clean = strings.ReplaceAll(clean, "\n", " ")

	existing, _ := LoadHistory(path)
	if len(existing) > 0 && existing[len(existing)-1] == clean {
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("criar diretório do histórico: %w", err)
	}

	format := detectHistoryFormat(path)
	var record string
	switch format {
	case formatFish:
		record = fmt.Sprintf("- cmd: %s\n  when: %d\n", escapeFishCmd(clean), time.Now().Unix())
	case formatZsh:
		if usesZshExtendedFormat(path) {
			record = fmt.Sprintf(": %d:0;%s\n", time.Now().Unix(), clean)
		} else {
			record = clean + "\n"
		}
	default:
		record = clean + "\n"
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("abrir histórico %s: %w", path, err)
	}
	defer f.Close()

	if _, err := f.WriteString(record); err != nil {
		return fmt.Errorf("gravar histórico %s: %w", path, err)
	}
	return nil
}

func isBashTimestampLine(line string) bool {
	if !strings.HasPrefix(line, "#") || len(line) < 2 {
		return false
	}
	_, err := strconv.ParseInt(strings.TrimSpace(line[1:]), 10, 64)
	return err == nil
}

func parseZshHistoryLine(line string) string {
	// Formato estendido do zsh: ": 1700000000:0;comando"
	if strings.HasPrefix(line, ": ") {
		if idx := strings.IndexByte(line, ';'); idx >= 0 {
			return line[idx+1:]
		}
	}
	return line
}

func usesZshExtendedFormat(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for i := 0; i < 10 && scanner.Scan(); i++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		return strings.HasPrefix(line, ": ") && strings.Contains(line, ";")
	}
	return false
}

func escapeFishCmd(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return s
}

func unescapeFishCmd(s string) string {
	var sb strings.Builder
	sb.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'n':
				sb.WriteByte('\n')
				i++
				continue
			case '\\':
				sb.WriteByte('\\')
				i++
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return filepath.Clean(p)
}
