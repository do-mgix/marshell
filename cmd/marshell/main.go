package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"marshell/internal/config"
	"marshell/internal/tui"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	cfgPath := flag.String("config", "", "caminho do arquivo config.toml (padrão: ~/.config/marshell/config.toml)")
	workDir := flag.String("dir", "", "diretório inicial de trabalho (Dir Y)")
	cwdFile := flag.String("cwd-file", "", "arquivo onde gravar o work_dir final para integração de cd com o shell pai")
	shellInit := flag.String("shell-init", "", "imprime função wrapper de shell para cd real ao sair (bash, zsh ou fish)")
	flag.Parse()

	if strings.TrimSpace(*shellInit) != "" {
		script, err := shellInitScript(*shellInit)
		if err != nil {
			fmt.Fprintf(os.Stderr, "marshell: %v\n", err)
			os.Exit(1)
		}
		fmt.Print(script)
		return
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshell: erro ao carregar configuração: %v\n", err)
		os.Exit(1)
	}

	model, err := tui.NewAppModel(cfg, *workDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "marshell: erro ao inicializar aplicação: %v\n", err)
		os.Exit(1)
	}
	targetCwdFile := strings.TrimSpace(*cwdFile)
	if targetCwdFile == "" {
		targetCwdFile = strings.TrimSpace(os.Getenv("MARSHELL_CWD_FILE"))
	}
	if targetCwdFile != "" {
		model.SetCwdFile(targetCwdFile)
	}
	defer model.Cleanup()

	// Habilita modifyOtherKeys nível 1 quando rodando em TTY para que Ctrl+1..Ctrl+9
	// sejam diferenciados sem alterar teclas ASCII padrão (Enter, Esc, Ctrl+c, etc.).
	if fi, statErr := os.Stdout.Stat(); statErr == nil && (fi.Mode()&os.ModeCharDevice) != 0 {
		_, _ = os.Stdout.WriteString("\x1b[>4;1m")
		defer func() { _, _ = os.Stdout.WriteString("\x1b[>4;0m") }()
	}

	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "marshell: erro na execução: %v\n", err)
		os.Exit(1)
	}
}

func shellInitScript(shellName string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(shellName)) {
	case "bash", "zsh":
		return `marshell() {
  local tmp cwd exit_code
  tmp="$(mktemp "${TMPDIR:-/tmp}/marshell-cwd.XXXXXX")" || return 1
  command marshell -cwd-file "$tmp" "$@"
  exit_code=$?
  if [ -f "$tmp" ]; then
    IFS= read -r cwd < "$tmp"
    rm -f -- "$tmp"
    if [ -n "$cwd" ] && [ "$cwd" != "$PWD" ] && [ -d "$cwd" ]; then
      builtin cd -- "$cwd"
    fi
  fi
  return "$exit_code"
}
`, nil
	case "fish":
		return `function marshell --wraps marshell
  set -l tmp (mktemp (set -q TMPDIR; and echo $TMPDIR; or echo /tmp)/marshell-cwd.XXXXXX)
  command marshell -cwd-file "$tmp" $argv
  set -l exit_code $status
  if test -f "$tmp"
    set -l cwd (string trim -- (cat "$tmp"))
    rm -f -- "$tmp"
    if test -n "$cwd"; and test "$cwd" != "$PWD"; and test -d "$cwd"
      builtin cd -- "$cwd"
    end
  end
  return $exit_code
end
`, nil
	default:
		return "", fmt.Errorf("shell não suportado %q (use bash, zsh ou fish)", shellName)
	}
}
