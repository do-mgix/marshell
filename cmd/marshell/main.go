package main

import (
	"flag"
	"fmt"
	"os"

	"marshell/internal/config"
	"marshell/internal/tui"

	tea "github.com/charmbracelet/bubbletea"
)

func main() {
	cfgPath := flag.String("config", "", "caminho do arquivo config.toml (padrão: ~/.config/marshell/config.toml)")
	workDir := flag.String("dir", "", "diretório inicial de trabalho (Dir Y)")
	flag.Parse()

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
	defer model.Cleanup()

	p := tea.NewProgram(model, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "marshell: erro na execução: %v\n", err)
		os.Exit(1)
	}
}
