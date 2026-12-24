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
		SessionID:   "20261224-175000-abc123",
	}
	args := ExpandArgs(
		[]string{
			"-p", "{{prompt}}",
			"--dir={{dir}}",
			"--research", "{{research_dir}}",
			"--work", "{{work_dir}}",
			"--ctx={{context_file}}",
			"--spec", "{{spec_file}}",
			"--conversation={{session_id}}",
			"--model={{model}}",
		},
		req,
		"/tmp/work-y",
		"gemini-4-neon-high",
	)

	want := []string{
		"-p", dangerousPrompt,
		"--dir=/tmp/work-y",
		"--research", "/tmp/research-x",
		"--work", "/tmp/work-y",
		"--ctx=/tmp/ctx.md",
		"--spec", "/tmp/research-x/spec.md",
		"--conversation=20261224-175000-abc123",
		"--model=gemini-4-neon-high",
	}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestCLIRunnerAutoInjectsModelFlagWhenConfigured(t *testing.T) {
	tmp := t.TempDir()
	runner := NewCLIRunner(config.AgentConfig{
		Name:    "research",
		Role:    config.RoleResearch,
		Mode:    config.ModeStream,
		Command: "agy",
		Model:   "gemini-4-neon-high",
		Args:    []string{"-p", "{{prompt}}"},
	})
	cmd, err := runner.BuildInteractiveCmd(RunRequest{
		Prompt:      "analise X",
		ResearchDir: tmp,
		SessionID:   "sess-42",
	})
	if err != nil {
		t.Fatalf("BuildInteractiveCmd error: %v", err)
	}
	// cmd.Args[0] é o binário; os argumentos seguintes devem conter --model <model> -p <prompt>
	wantArgs := []string{"agy", "--model", "gemini-4-neon-high", "-p", "analise X"}
	if len(cmd.Args) != len(wantArgs) {
		t.Fatalf("cmd.Args = %+v, want %+v", cmd.Args, wantArgs)
	}
	for i := range wantArgs {
		if cmd.Args[i] != wantArgs[i] {
			t.Fatalf("cmd.Args[%d] = %q, want %q", i, cmd.Args[i], wantArgs[i])
		}
	}

	foundSessionEnv := false
	for _, env := range cmd.Env {
		if env == "MARSHELL_SESSION_ID=sess-42" {
			foundSessionEnv = true
			break
		}
	}
	if !foundSessionEnv {
		t.Fatal("expected MARSHELL_SESSION_ID=sess-42 in cmd.Env")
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
		SessionID:   "sess-1",
	}

	researchRunner := NewCLIRunner(config.AgentConfig{
		Name:    "research",
		Role:    config.RoleResearch,
		Mode:    config.ModeStream,
		Command: "agy",
		Args:    []string{"-p", "{{dir}}", "--conversation={{session_id}}"},
	})
	cmdX, err := researchRunner.BuildInteractiveCmd(req)
	if err != nil {
		t.Fatalf("BuildInteractiveCmd research error: %v", err)
	}
	if cmdX.Dir != dirX {
		t.Fatalf("research cmd.Dir = %q, want %q", cmdX.Dir, dirX)
	}
	if len(cmdX.Args) < 4 || cmdX.Args[2] != dirX || cmdX.Args[3] != "--conversation=sess-1" {
		t.Fatalf("unexpected research args = %+v", cmdX.Args)
	}

	codeRunner := NewCLIRunner(config.AgentConfig{
		Name:    "agy-code",
		Role:    config.RoleCode,
		Mode:    config.ModeInteractive,
		Command: "agy",
		Args:    []string{"-i", "{{dir}}"},
	})
	cmdY, err := codeRunner.BuildInteractiveCmd(req)
	if err != nil {
		t.Fatalf("BuildInteractiveCmd code error: %v", err)
	}
	if cmdY.Dir != dirY {
		t.Fatalf("code cmd.Dir = %q, want %q", cmdY.Dir, dirY)
	}
	if len(cmdY.Args) < 3 || cmdY.Args[2] != dirY {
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
		Args:    []string{"-c", `printf "cwd=%s\nsid=%s\nprompt=%s\n" "$(pwd)" "$2" "$1"; printf "errline\n" >&2`, "_", "{{prompt}}", "{{session_id}}"},
	})

	ch, err := runner.RunStream(context.Background(), RunRequest{
		Prompt:      "teste $(echo nao-executa)",
		ResearchDir: filepath.Join(tmp, "dirX"),
		WorkDir:     dirY,
		SessionID:   "sess-stream-99",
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
	if !strings.Contains(out, "sid=sess-stream-99") {
		t.Fatalf("expected sid=sess-stream-99 in output, got %q", out)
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
