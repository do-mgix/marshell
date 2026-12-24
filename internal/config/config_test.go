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

	if cfg.DefaultAgent != "research" {
		t.Fatalf("expected default_agent=research, got %q", cfg.DefaultAgent)
	}
	if cfg.SubmitKey != "enter" {
		t.Fatalf("expected submit_key=enter, got %q", cfg.SubmitKey)
	}
	if strings.HasPrefix(cfg.ResearchDir, "~") {
		t.Fatalf("expected expanded research_dir, got %q", cfg.ResearchDir)
	}
	if len(cfg.Agents) < 4 {
		t.Fatalf("expected at least 4 agents, got %d", len(cfg.Agents))
	}
	if a, ok := cfg.FindAgent("claude"); !ok || a.Role != RoleCode {
		t.Fatalf("expected claude agent with role code, got %+v (ok=%v)", a, ok)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	tmp := t.TempDir()
	badPath := filepath.Join(tmp, "bad.toml")
	content := `
submit_key = "invalid"
[[agents]]
name = "a"
role = "code"
command = "echo"
`
	if err := os.WriteFile(badPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write bad config: %v", err)
	}
	if _, err := Load(badPath); err == nil {
		t.Fatal("expected error for invalid submit_key, got nil")
	}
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
