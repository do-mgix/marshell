package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"marshell/internal/agent"
	"marshell/internal/config"

	tea "github.com/charmbracelet/bubbletea"
)

func newTestAppModel(t *testing.T) (*AppModel, string, string) {
	t.Helper()
	tmp := t.TempDir()
	researchDir := filepath.Join(tmp, "research")
	workDir := filepath.Join(tmp, "projectA")
	_ = os.MkdirAll(researchDir, 0o755)
	_ = os.MkdirAll(workDir, 0o755)

	cfg := &config.Config{
		ResearchDir:  researchDir,
		DefaultAgent: "research",
		SubmitKey:    "enter",
		SessionsDir:  filepath.Join(tmp, "sessions"),
		FavoriteDirs: []string{researchDir, workDir},
		Agents: []config.AgentConfig{
			{
				Name:        "research",
				Role:        config.RoleResearch,
				Type:        "cli",
				Command:     "sh",
				Args:        []string{"-c", `printf "%s" "$1"`, "_", "{{prompt}}"},
				ContextPath: filepath.Join(tmp, "contexts", "research.md"),
			},
			{
				Name:        "claude",
				Role:        config.RoleCode,
				Type:        "cli",
				Command:     "sh",
				Args:        []string{"-c", `printf "%s" "$1"`, "_", "{{prompt}}"},
				ContextPath: filepath.Join(tmp, "contexts", "claude.md"),
			},
		},
	}

	m, err := NewAppModel(cfg, workDir)
	if err != nil {
		t.Fatalf("NewAppModel error: %v", err)
	}
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 30})
	return m, researchDir, workDir
}

func TestPickerFuzzyFilter(t *testing.T) {
	p := NewPickerModel()
	p.Open("Dirs", []PickerItem{
		{Label: "~/projetos/marshell", Value: "/home/u/projetos/marshell", Tag: "fav"},
		{Label: "~/pesquisa", Value: "/home/u/pesquisa", Tag: "fav"},
		{Label: "~/projetos/api-backend", Value: "/home/u/projetos/api-backend", Tag: "recent"},
	})

	for _, r := range "mrsh" {
		p.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if len(p.Filtered) == 0 || p.Filtered[0].Value != "/home/u/projetos/marshell" {
		t.Fatalf("expected marshell matched first, got %+v", p.Filtered)
	}

	item, ok, cancelled, _ := p.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !ok || cancelled || item.Value != "/home/u/projetos/marshell" {
		t.Fatalf("unexpected enter result: item=%+v ok=%v cancelled=%v", item, ok, cancelled)
	}
}

func TestWorkDirSuggestionRequiresExplicitConfirmation(t *testing.T) {
	m, _, workDir := newTestAppModel(t)
	otherDir := filepath.Join(filepath.Dir(workDir), "projectB")
	_ = os.MkdirAll(otherDir, 0o755)

	m.agentRunning = true
	m.agentRunID = 1
	m.agentTarget = "claude"
	m.agentBuf.WriteString("Sugestão:\n@marshell:workdir " + otherDir + "\n")

	m.handleAgentChunk(agentChunkMsg{
		runID: 1,
		chunk: agent.StreamChunk{Done: true},
	})

	if m.mode != ModeConfirmDir {
		t.Fatalf("expected ModeConfirmDir, got %v", m.mode)
	}
	if m.session.Meta.WorkDir != workDir {
		t.Fatalf("work_dir must not change before confirmation, got %s", m.session.Meta.WorkDir)
	}

	view := m.renderBottomBar()
	if !strings.Contains(view, "Mudar work_dir para "+otherDir+"? [y/n]") {
		t.Fatalf("expected confirmation prompt in bottom bar, got %q", view)
	}

	// Recusa com 'n' mantém o diretório atual.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.mode != ModeNormal || m.session.Meta.WorkDir != workDir {
		t.Fatalf("expected decline to preserve work_dir, mode=%v dir=%s", m.mode, m.session.Meta.WorkDir)
	}

	// Nova sugestão aceita com 'y' altera o diretório.
	m.pendingWorkDir = otherDir
	m.mode = ModeConfirmDir
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if m.mode != ModeNormal || m.session.Meta.WorkDir != otherDir {
		t.Fatalf("expected confirm 'y' to update work_dir to %s, got %s", otherDir, m.session.Meta.WorkDir)
	}
}

func TestResetCommandLocallyWithoutLLM(t *testing.T) {
	m, _, _ := newTestAppModel(t)
	ctxPath := m.cfg.Agents[0].ContextPath
	_ = os.MkdirAll(filepath.Dir(ctxPath), 0o755)
	_ = os.WriteFile(ctxPath, []byte("notas antigas"), 0o644)

	m.executeCommand(":reset")
	if m.errMsg != "" {
		t.Fatalf("unexpected error on :reset: %s", m.errMsg)
	}
	data, err := os.ReadFile(ctxPath)
	if err != nil || len(data) != 0 {
		t.Fatalf("expected context file cleared, got %d bytes (err=%v)", len(data), err)
	}
}

func TestSearchLinesStripsANSI(t *testing.T) {
	content := "linha 0\n\x1b[32mResultado\x1b[0m importante\nlinha 2\nresultado final"
	matches := FindMatchingLines(content, "resultado")
	if len(matches) != 2 || matches[0] != 1 || matches[1] != 3 {
		t.Fatalf("unexpected matches: %+v", matches)
	}
}
