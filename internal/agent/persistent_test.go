package agent

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"marshell/internal/config"
)

func TestCLIRunnerBuildPersistentArgsForAgy(t *testing.T) {
	r := NewCLIRunner(config.AgentConfig{
		Name:    "research",
		Role:    config.RoleResearch,
		Mode:    config.ModeStream,
		Command: "agy",
		Model:   "gemini-4-neon-high",
		Args:    []string{"--effort", "high", "-p", "{{prompt}}"},
	})
	if !r.SupportsPersistent() {
		t.Fatal("expected agy research stream agent to support persistent session")
	}

	got := r.buildPersistentArgs(RunRequest{ResearchDir: "/tmp/docs"}, "/tmp/docs")
	want := []string{
		"--model", "gemini-4-neon-high",
		"--effort", "high",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"-p", "",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected persistent args:\n got: %#v\nwant: %#v", got, want)
	}

	// Agente de código não usa modo pesquisa persistente.
	codeRunner := NewCLIRunner(config.AgentConfig{
		Name:    "agy-code",
		Role:    config.RoleCode,
		Mode:    config.ModeStream,
		Command: "agy",
		Args:    []string{"-p", "{{prompt}}"},
	})
	if codeRunner.SupportsPersistent() {
		t.Fatal("code role agent should not use persistent research session")
	}
}

func TestPersistentSessionMultiTurnAndCleanClose(t *testing.T) {
	// Script POSIX sh simulando um processo `agy --input-format stream-json --output-format stream-json`
	// que mantém estado (contador de turnos e PID) vivo entre múltiplos turnos até EOF/Close.
	script := `
printf '{"event":"init","conversation_id":"conv-test-1"}\n'
turn=0
while IFS= read -r line; do
  turn=$((turn + 1))
  printf '{"event":"step_update","step_update":{"conversation_id":"conv-test-1","state":"ACTIVE","step_type":"agent_response","text_delta":"turno %d pid %d"}}\n' "$turn" "$$"
  printf '{"event":"result","result":{"conversation_id":"conv-test-1","status":"SUCCESS","response":"turno %d pid %d"}}\n' "$turn" "$$"
done
`
	r := NewCLIRunner(config.AgentConfig{
		Name:    "research",
		Role:    config.RoleResearch,
		Mode:    config.ModeStream,
		Command: "sh",
		Args:    []string{"-c", script, "--input-format", "stream-json"},
	})
	if !r.SupportsPersistent() {
		t.Fatal("expected stream-json research runner to support persistent session")
	}

	ps, err := r.StartPersistent(RunRequest{ResearchDir: t.TempDir()})
	if err != nil {
		t.Fatalf("StartPersistent error: %v", err)
	}
	defer ps.Close()

	waitTurn := func(prompt string) (string, string) {
		t.Helper()
		if err := ps.SendPrompt(prompt); err != nil {
			t.Fatalf("SendPrompt(%q) error: %v", prompt, err)
		}
		var text strings.Builder
		var convID string
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev, ok := <-ps.Events():
				if !ok {
					t.Fatal("events channel closed unexpectedly")
				}
				switch ev.Type {
				case PersistentEventInit:
					convID = ev.ConversationID
				case PersistentEventChunk:
					text.WriteString(ev.Text)
				case PersistentEventTurnDone:
					if ev.ConversationID != "" {
						convID = ev.ConversationID
					}
					return text.String(), convID
				case PersistentEventErr:
					t.Fatalf("unexpected error event: %v", ev.Err)
				}
			case <-deadline:
				t.Fatalf("timeout waiting for turn %q", prompt)
			}
		}
	}

	resp1, conv1 := waitTurn("primeira pergunta")
	if !strings.HasPrefix(resp1, "turno 1 pid ") || conv1 != "conv-test-1" {
		t.Fatalf("unexpected turn 1: resp=%q conv=%q", resp1, conv1)
	}
	if !ps.Alive() {
		t.Fatal("expected persistent session alive after turn 1")
	}

	resp2, conv2 := waitTurn("segunda pergunta")
	if !strings.HasPrefix(resp2, "turno 2 pid ") || conv2 != conv1 {
		t.Fatalf("unexpected turn 2: resp=%q conv=%q", resp2, conv2)
	}
	// Confirma que ambos os turnos rodaram no MESMO processo (mesmo PID).
	pid1 := strings.TrimPrefix(resp1, "turno 1 pid ")
	pid2 := strings.TrimPrefix(resp2, "turno 2 pid ")
	if pid1 != pid2 {
		t.Fatalf("expected same persistent PID across turns, got %s vs %s", pid1, pid2)
	}

	ps.Close()
	if ps.Alive() {
		t.Fatal("expected persistent session dead after Close()")
	}
}
