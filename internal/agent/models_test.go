package agent

import (
	"reflect"
	"testing"

	"marshell/internal/config"
)

func TestParseAichatAndAgyModelsOutput(t *testing.T) {
	aichatOut := `
gemini:gemini-3.5-flash-lite
gemini:gemini-3.5-flash
gemini:gemini-3.5-flash
gemini:gemini-pro-latest
`
	gotAichat := ParseAichatModelsOutput(aichatOut)
	if len(gotAichat) != 3 || gotAichat[0].ID != "gemini:gemini-3.5-flash-lite" || gotAichat[2].ID != "gemini:gemini-pro-latest" {
		t.Fatalf("unexpected parsed aichat models: %+v", gotAichat)
	}

	agyOut := "Fetching available models...\ngemini-4-neon-high\tGemini Neon (High)\nclaude-sonnet-5-5-high\tClaude Sonnet 5.5 (High)\n"
	gotAgy := ParseAgyModelsOutput(agyOut)
	if len(gotAgy) != 2 || gotAgy[0].ID != "gemini-4-neon-high" || gotAgy[0].Display != "Gemini Neon (High)" || gotAgy[1].ID != "claude-sonnet-5-5-high" {
		t.Fatalf("unexpected parsed agy models: %+v", gotAgy)
	}
}

func TestDangerouslySkipPermissionsFlagInjection(t *testing.T) {
	// agy (stream e persistent) recebe --dangerously-skip-permissions quando habilitado.
	agyRunner := NewCLIRunner(config.AgentConfig{
		Name:                 "research",
		Role:                 config.RoleResearch,
		Mode:                 config.ModeStream,
		Command:              "agy",
		Model:                "gemini-4-neon-high",
		DangerouslySkipPerms: true,
		Args:                 []string{"-p", "{{prompt}}"},
	})
	gotStream := agyRunner.buildArgs(RunRequest{Prompt: "oi"}, "/tmp/docs")
	wantStream := []string{"--dangerously-skip-permissions", "--model", "gemini-4-neon-high", "-p", "oi"}
	if !reflect.DeepEqual(gotStream, wantStream) {
		t.Fatalf("unexpected agy stream args:\n got: %#v\nwant: %#v", gotStream, wantStream)
	}
	gotPersist := agyRunner.buildPersistentArgs(RunRequest{}, "/tmp/docs")
	wantPersist := []string{"--dangerously-skip-permissions", "--model", "gemini-4-neon-high", "--input-format", "stream-json", "--output-format", "stream-json", "-p", ""}
	if !reflect.DeepEqual(gotPersist, wantPersist) {
		t.Fatalf("unexpected agy persistent args:\n got: %#v\nwant: %#v", gotPersist, wantPersist)
	}

	// aichat NÃO recebe --dangerously-skip-permissions (flag inexistente no aichat), mas recebe --model.
	aichatRunner := NewCLIRunner(config.AgentConfig{
		Name:                 "aichat-research",
		Role:                 config.RoleResearch,
		Mode:                 config.ModeStream,
		Command:              "aichat",
		Model:                "gemini:gemini-3.5-flash",
		DangerouslySkipPerms: true,
		Args:                 []string{"-s", "{{session_id}}", "--save-session", "{{prompt}}"},
	})
	gotAichat := aichatRunner.buildArgs(RunRequest{SessionID: "s1", Prompt: "oi"}, "/tmp/docs")
	wantAichat := []string{"--model", "gemini:gemini-3.5-flash", "-s", "s1", "--save-session", "oi"}
	if !reflect.DeepEqual(gotAichat, wantAichat) {
		t.Fatalf("unexpected aichat args:\n got: %#v\nwant: %#v", gotAichat, wantAichat)
	}
}
