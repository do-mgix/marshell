package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"marshell/internal/config"
)

func TestExpandArgs(t *testing.T) {
	args := ExpandArgs(
		[]string{"-p", "{{prompt}}", "--ctx={{context_file}}", "--dir", "{{dir}}", "--spec", "{{spec_file}}"},
		RunRequest{
			Prompt:      "implemente X",
			ContextFile: "/tmp/ctx.md",
			Dir:         "/tmp/proj",
			SpecFile:    "/tmp/spec.md",
		},
	)
	want := []string{"-p", "implemente X", "--ctx=/tmp/ctx.md", "--dir", "/tmp/proj", "--spec", "/tmp/spec.md"}
	for i := range want {
		if args[i] != want[i] {
			t.Fatalf("arg[%d] = %q, want %q", i, args[i], want[i])
		}
	}
}

func TestCLIRunnerStreamAndCancel(t *testing.T) {
	runner := NewCLIRunner(config.AgentConfig{
		Name:    "echo-agent",
		Role:    config.RoleCode,
		Type:    "cli",
		Command: "sh",
		Args:    []string{"-c", `printf "linha 1: %s\n" "$1"; printf "linha 2\n"`, "_", "{{prompt}}"},
	})

	ch, err := runner.Run(context.Background(), RunRequest{
		Prompt: "teste",
		Dir:    t.TempDir(),
	})
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}

	var buf strings.Builder
	var last StreamChunk
	for c := range ch {
		buf.WriteString(c.Text)
		if c.Done {
			last = c
		}
	}
	if !last.Done || last.Err != nil {
		t.Fatalf("expected clean finish, got %+v", last)
	}
	if !strings.Contains(buf.String(), "linha 1: teste") || !strings.Contains(buf.String(), "linha 2") {
		t.Fatalf("unexpected stream output: %q", buf.String())
	}

	// Testa cancelamento com context.
	sleepRunner := NewCLIRunner(config.AgentConfig{
		Name:    "sleep-agent",
		Role:    config.RoleCode,
		Type:    "cli",
		Command: "sh",
		Args:    []string{"-c", "sleep 30"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	ch2, err := sleepRunner.Run(ctx, RunRequest{Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("sleep Run error: %v", err)
	}
	for c := range ch2 {
		if c.Done {
			last = c
		}
	}
	if last.Err == nil {
		t.Fatal("expected cancel error, got nil")
	}
}

func TestWorkDirSuggestionAndConfirm(t *testing.T) {
	p, ok := DetectWorkDirSuggestion("Analisei o projeto.\n@marshell:workdir /tmp/outro-projeto\nPronto.")
	if !ok || p != "/tmp/outro-projeto" {
		t.Fatalf("unexpected detection: path=%q ok=%v", p, ok)
	}

	if NeedsWorkDirConfirm("/home/mine/proj", "/home/mine/proj/sub/pkg") {
		t.Fatal("subfolder should not require workdir confirmation")
	}
	if !NeedsWorkDirConfirm("/home/mine/proj", "/home/mine/outro") {
		t.Fatal("external directory should require workdir confirmation")
	}
}
