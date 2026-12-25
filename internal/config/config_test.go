package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndDefaults(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := os.WriteFile(cfgPath, []byte(ExampleConfigTOML), 0o644); err != nil {
		t.Fatalf("write example config: %v", err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.DefaultAgent != "agy-research" {
		t.Fatalf("expected default_agent=agy-research, got %q", cfg.DefaultAgent)
	}
	if cfg.SubmitKey != "enter" {
		t.Fatalf("expected submit_key=enter, got %q", cfg.SubmitKey)
	}
	if !cfg.Vista.Enabled || cfg.Vista.Binary != "vista" || len(cfg.Vista.StaticArgs) != 0 || len(cfg.Vista.PlayArgs) == 0 {
		t.Fatalf("unexpected default [vista] config: %+v", cfg.Vista)
	}
	if strings.HasPrefix(cfg.ResearchDir, "~") {
		t.Fatalf("expected expanded research_dir, got %q", cfg.ResearchDir)
	}
	if !strings.HasSuffix(cfg.ResearchDir, filepath.Join(".marshell", "docs")) {
		t.Fatalf("expected default research_dir ending in .marshell/docs, got %q", cfg.ResearchDir)
	}
	if !strings.HasSuffix(DefaultConfigPath(), filepath.Join(".marshell", "config.toml")) {
		t.Fatalf("expected DefaultConfigPath ending in .marshell/config.toml, got %q", DefaultConfigPath())
	}
	if !strings.HasSuffix(cfg.SessionsDir, filepath.Join(".marshell", "sessions")) {
		t.Fatalf("expected default sessions_dir ending in .marshell/sessions, got %q", cfg.SessionsDir)
	}
	if len(cfg.Agents) != 4 {
		t.Fatalf("expected 4 default agents (agy + aichat), got %d", len(cfg.Agents))
	}

	res, ok := cfg.FindAgent("agy-research")
	if !ok || res.Command != "agy" || res.Role != RoleResearch || res.Mode != ModeStream {
		t.Fatalf("unexpected agy-research agent: %+v (ok=%v)", res, ok)
	}

	code, ok := cfg.FindAgent("agy-code")
	if !ok || code.Command != "agy" || code.Role != RoleCode || code.Mode != ModeInteractive {
		t.Fatalf("unexpected agy-code agent: %+v (ok=%v)", code, ok)
	}

	aiRes, ok := cfg.FindAgent("aichat-research")
	if !ok || aiRes.Command != "aichat" || aiRes.Role != RoleResearch || aiRes.Mode != ModeStream {
		t.Fatalf("unexpected aichat-research agent: %+v (ok=%v)", aiRes, ok)
	}

	aiCode, ok := cfg.FindAgent("aichat-code")
	if !ok || aiCode.Command != "aichat" || aiCode.Role != RoleCode || !strings.Contains(strings.ToLower(aiCode.Description), "não recomendado") {
		t.Fatalf("unexpected aichat-code agent: %+v (ok=%v)", aiCode, ok)
	}
}

func TestLoadOptionalModelAndValidation(t *testing.T) {
	tmp := t.TempDir()

	t.Run("parses optional model field", func(t *testing.T) {
		p := filepath.Join(tmp, "model.toml")
		content := `
[[agents]]
name = "research"
role = "research"
mode = "stream"
command = "agy"
model = "gemini-4-neon-high"
args = ["-p", "{{prompt}}"]
`
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write model config: %v", err)
		}
		cfg, err := Load(p)
		if err != nil {
			t.Fatalf("Load failed: %v", err)
		}
		if cfg.Agents[0].Model != "gemini-4-neon-high" {
			t.Fatalf("expected model=gemini-4-neon-high, got %q", cfg.Agents[0].Model)
		}
	})

	t.Run("invalid submit_key", func(t *testing.T) {
		badPath := filepath.Join(tmp, "bad_submit.toml")
		content := `
submit_key = "invalid"
[[agents]]
name = "a"
role = "code"
command = "agy"
`
		if err := os.WriteFile(badPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write bad config: %v", err)
		}
		if _, err := Load(badPath); err == nil {
			t.Fatal("expected error for invalid submit_key, got nil")
		}
	})

	t.Run("invalid agent mode", func(t *testing.T) {
		badPath := filepath.Join(tmp, "bad_mode.toml")
		content := `
[[agents]]
name = "a"
role = "code"
mode = "teleport"
command = "agy"
`
		if err := os.WriteFile(badPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write bad mode config: %v", err)
		}
		if _, err := Load(badPath); err == nil {
			t.Fatal("expected error for invalid mode, got nil")
		}
	})

	t.Run("default mode is stream when omitted", func(t *testing.T) {
		okPath := filepath.Join(tmp, "default_mode.toml")
		content := `
[[agents]]
name = "a"
role = "research"
command = "agy"
`
		if err := os.WriteFile(okPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write default mode config: %v", err)
		}
		cfg, err := Load(okPath)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.Agents[0].Mode != ModeStream {
			t.Fatalf("expected default mode=stream, got %q", cfg.Agents[0].Mode)
		}
	})
}

func TestEnsureDefaultConfigFile(t *testing.T) {
	tmp := t.TempDir()
	target := filepath.Join(tmp, "nested", "config.toml")
	created, err := EnsureDefaultConfigFile(target)
	if err != nil {
		t.Fatalf("EnsureDefaultConfigFile error: %v", err)
	}
	if !created {
		t.Fatal("expected created=true on first call")
	}
	createdAgain, err := EnsureDefaultConfigFile(target)
	if err != nil {
		t.Fatalf("EnsureDefaultConfigFile second call error: %v", err)
	}
	if createdAgain {
		t.Fatal("expected created=false on second call")
	}
}

func TestEnsureResearchInstructionsCreatesOnceAndPreservesCustom(t *testing.T) {
	tmp := t.TempDir()
	dirX := filepath.Join(tmp, ".marshell", "docs")

	created, path, err := EnsureResearchInstructions(dirX)
	if err != nil {
		t.Fatalf("EnsureResearchInstructions error: %v", err)
	}
	if !created || filepath.Base(path) != "GEMINI.md" {
		t.Fatalf("expected created GEMINI.md, got created=%v path=%q", created, path)
	}
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "Agente de Pesquisa") {
		t.Fatalf("unexpected GEMINI.md content: %q (err=%v)", string(data), err)
	}

	// Customiza o arquivo e garante que não será sobrescrito.
	if err := os.WriteFile(path, []byte("# Custom Research Rules"), 0o644); err != nil {
		t.Fatalf("write custom GEMINI.md: %v", err)
	}
	createdAgain, _, err := EnsureResearchInstructions(dirX)
	if err != nil {
		t.Fatalf("second EnsureResearchInstructions error: %v", err)
	}
	if createdAgain {
		t.Fatal("expected created=false when GEMINI.md already exists")
	}
	after, _ := os.ReadFile(path)
	if string(after) != "# Custom Research Rules" {
		t.Fatalf("expected custom GEMINI.md preserved, got %q", string(after))
	}
}

func TestDangerouslySkipPermissionsPerAgentAndGlobal(t *testing.T) {
	tmp := t.TempDir()

	// 1. Por agente (dangerously_skip_permissions ou alias yolo).
	perAgentPath := filepath.Join(tmp, "per_agent.toml")
	perAgentTOML := `
[[agents]]
name = "research"
role = "research"
command = "agy"
yolo = true

[[agents]]
name = "agy-code"
role = "code"
command = "agy"
`
	if err := os.WriteFile(perAgentPath, []byte(perAgentTOML), 0o644); err != nil {
		t.Fatalf("write per_agent.toml: %v", err)
	}
	cfg1, err := Load(perAgentPath)
	if err != nil {
		t.Fatalf("Load per_agent.toml error: %v", err)
	}
	if cfg1.DangerouslySkipPerms || cfg1.Yolo {
		t.Fatal("expected global yolo false when only per-agent is set")
	}
	if !cfg1.Agents[0].DangerouslySkipPerms || !cfg1.Agents[0].Yolo {
		t.Fatalf("expected research yolo enabled, got %+v", cfg1.Agents[0])
	}
	if cfg1.Agents[1].DangerouslySkipPerms {
		t.Fatalf("expected agy-code yolo disabled, got %+v", cfg1.Agents[1])
	}

	// 2. Global (todos yolo).
	globalPath := filepath.Join(tmp, "global.toml")
	globalTOML := `
dangerously_skip_permissions = true

[[agents]]
name = "research"
role = "research"
command = "agy"

[[agents]]
name = "agy-code"
role = "code"
command = "agy"
`
	if err := os.WriteFile(globalPath, []byte(globalTOML), 0o644); err != nil {
		t.Fatalf("write global.toml: %v", err)
	}
	cfg2, err := Load(globalPath)
	if err != nil {
		t.Fatalf("Load global.toml error: %v", err)
	}
	if !cfg2.DangerouslySkipPerms || !cfg2.Yolo {
		t.Fatal("expected global yolo true")
	}
	for _, a := range cfg2.Agents {
		if !a.DangerouslySkipPerms || !a.Yolo {
			t.Fatalf("expected global yolo propagated to %s, got %+v", a.Name, a)
		}
	}
}
