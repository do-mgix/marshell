package shell

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestExecutorStdoutAndStderr(t *testing.T) {
	ex := NewExecutor()
	ch, err := ex.RunStream(context.Background(), t.TempDir(), "printf 'hello\\n'; printf 'warn\\n' >&2")
	if err != nil {
		t.Fatalf("RunStream error: %v", err)
	}

	var out strings.Builder
	var last Chunk
	for c := range ch {
		out.WriteString(c.Text)
		if c.Done {
			last = c
		}
	}

	if !last.Done || last.ExitCode != 0 {
		t.Fatalf("expected exit 0, got %+v", last)
	}
	got := out.String()
	if !strings.Contains(got, "hello") || !strings.Contains(got, "warn") {
		t.Fatalf("expected stdout+stderr, got %q", got)
	}
}

func TestExecutorExitCodeAndCancel(t *testing.T) {
	ex := NewExecutor()

	ch, err := ex.RunStream(context.Background(), t.TempDir(), "exit 7")
	if err != nil {
		t.Fatalf("RunStream error: %v", err)
	}
	var last Chunk
	for c := range ch {
		if c.Done {
			last = c
		}
	}
	if last.ExitCode != 7 {
		t.Fatalf("expected exit code 7, got %d", last.ExitCode)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	ch2, err := ex.RunStream(ctx, t.TempDir(), "sleep 30")
	if err != nil {
		t.Fatalf("RunStream cancel error: %v", err)
	}
	for c := range ch2 {
		if c.Done {
			last = c
		}
	}
	if last.Err == nil {
		t.Fatal("expected cancellation error, got nil")
	}
}
