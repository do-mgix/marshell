package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"marshell/internal/config"
)

func TestExpandArgsAllPlaceholdersAndInjectionSafe(t *testing.T) {
	dangerousPrompt := "oi; rm -rf / && $(whoami)"
	req := RunRequest{
		Prompt:      dangerousPrompt,
		ResearchDir: "/tmp/research-x",
		WorkDir:     "/tmp/work-y",
		ContextFile: "/tmp/ctx.md",
		SpecFile:    "/tmp/research-x/spec.md",
	}
	args := ExpandArgs(
		[]string{
			"-p", "{{prompt}}",
			"--dir={{dir}}",
			"--research", "{{research_dir}}",
			"--work", "{{work_dir}}",
			"--ctx={{context_file}}",
			"--spec", "{{spec_file}}",
		},
		req,
		"/tmp/work-y",
	)

	want := []string{
		"-p", dangerousPrompt,
		"--dir=/tmp/work-y",
		"--research", "/tmp/research-x",
		"--work", "/tmp/work-y",
		"--ctx=/tmp/ctx.md",
		"--spec", "/tmp/research-x/spec.md",
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestCLIRunnerSelectsCorrectCmdDirByRole(t *testing.T) {
	tmp := t.TempDir()
	dirX := filepath.Join(tmp, "dirX")
	dirY := filepath.Join(tmp, "dirY")
	_ = os.MkdirAll(dirX, 0o755)
	_ = os.MkdirAll(dirY, 0o755)

	req := RunRequest{
		Prompt:      "hello",
		ResearchDir: dirX,
		WorkDir:     dirY,
	}

	researchRunner := NewCLIRunner(config.AgentConfig{
		Name:    "research",
		Role:    config.RoleResearch,
		Mode:    config.ModeInteractive,
		Command: "pwd",
		Args:    []string{"{{dir}}"},
	})
	cmdX, err := researchRunner.BuildInteractiveCmd(req)
	if err != nil {
		t.Fatalf("BuildInteractiveCmd research error: %v", err)
	}
	if cmdX.Dir != dirX {
		t.Fatalf("research cmd.Dir = %q, want %q", cmdX.Dir, dirX)
	}
	if len(cmdX.Args) < 2 || cmdX.Args[1] != dirX {
		t.Fatalf("research {{dir}} arg = %+v, want %q", cmdX.Args, dirX)
	}

	codeRunner := NewCLIRunner(config.AgentConfig{
		Name:    "claude",
		Role:    config.RoleCode,
		Mode:    config.ModeInteractive,
		Command: "pwd",
		Args:    []string{"{{dir}}"},
	})
	cmdY, err := codeRunner.BuildInteractiveCmd(req)
	if err != nil {
		t.Fatalf("BuildInteractiveCmd code error: %v", err)
	}
	if cmdY.Dir != dirY {
		t.Fatalf("code cmd.Dir = %q, want %q", cmdY.Dir, dirY)
	}
	if len(cmdY.Args) < 2 || cmdY.Args[1] != dirY {
		t.Fatalf("code {{dir}} arg = %+v, want %q", cmdY.Args, dirY)
	}
}

func TestCLIRunnerRunStreamAndGracefulCancel(t *testing.T) {
	tmp := t.TempDir()
	dirY := filepath.Join(tmp, "projectY")
	_ = os.MkdirAll(dirY, 0o755)

	runner := NewCLIRunner(config.AgentConfig{
		Name:    "mock-code",
		Role:    config.RoleCode,
		Mode:    config.ModeStream,
		Command: "sh",
		Args:    []string{"-c", `printf "cwd=%s\n" "$(pwd)"; printf "prompt=%s\n" "$1"; printf "errline\n" >&2`, "_", "{{prompt}}"},
	})

	ch, err := runner.RunStream(context.Background(), RunRequest{
		Prompt:      "teste $(echo nao-executa)",
		ResearchDir: filepath.Join(tmp, "dirX"),
		WorkDir:     dirY,
	})
	if err != nil {
		t.Fatalf("RunStream error: %v", err)
	}

	var buf strings.Builder
	var gotDone bool
	var gotErr error
	for ev := range ch {
		switch ev.Type {
		case EventChunk:
			buf.WriteString(ev.Text)
		case EventErr:
			gotErr = ev.Err
		case EventDone:
			gotDone = true
		}
	}
	if !gotDone || gotErr != nil {
		t.Fatalf("expected clean done without err, got done=%v err=%v", gotDone, gotErr)
	}
	out := buf.String()
	if !strings.Contains(out, "cwd="+dirY) {
		t.Fatalf("expected cwd=%s in output, got %q", dirY, out)
	}
	if !strings.Contains(out, "prompt=teste $(echo nao-executa)") {
		t.Fatalf("expected literal prompt without shell expansion, got %q", out)
	}
	if !strings.Contains(out, "errline") {
		t.Fatalf("expected stderr captured in stream, got %q", out)
	}

	// Testa cancelamento com SIGTERM -> SIGKILL em processo que ignora SIGTERM.
	stubborn := NewCLIRunner(config.AgentConfig{
		Name:    "stubborn",
		Role:    config.RoleCode,
		Mode:    config.ModeStream,
		Command: "sh",
		Args:    []string{"-c", "trap '' TERM; sleep 30"},
	})
	stubborn.gracefulTimeout = 100 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	ch2, err := stubborn.RunStream(ctx, RunRequest{WorkDir: dirY})
	if err != nil {
		t.Fatalf("stubborn RunStream error: %v", err)
	}
	var cancelErr error
	for ev := range ch2 {
		if ev.Type == EventErr {
			cancelErr = ev.Err
		}
	}
	if cancelErr == nil {
		t.Fatal("expected cancel error from EventErr, got nil")
	}
}

func TestWorkDirSuggestionAndConfirm(t *testing.T) {
	p, ok := DetectWorkDirSuggestion("Sugestão:\nMARSHELL_SUGGEST_DIR: /tmp/outro-projeto\nPronto.")
	if !ok || p != "/tmp/outro-projeto" {
		t.Fatalf("unexpected detection for MARSHELL_SUGGEST_DIR: path=%q ok=%v", p, ok)
	}

	p2, ok2 := DetectWorkDirSuggestion("@marshell:workdir /tmp/legado")
	if !ok2 || p2 != "/tmp/legado" {
		t.Fatalf("unexpected detection for @marshell:workdir: path=%q ok=%v", p2, ok2)
	}

	if NeedsWorkDirConfirm("/home/mine/proj", "/home/mine/proj/sub/pkg") {
		t.Fatal("subfolder should not require workdir confirmation")
	}
	if !NeedsWorkDirConfirm("/home/mine/proj", "/home/mine/outro") {
		t.Fatal("external directory should require workdir confirmation")
	}
}
