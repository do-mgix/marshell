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
	if len(cfg.Agents) < 5 {
		t.Fatalf("expected at least 5 agents, got %d", len(cfg.Agents))
	}
	if a, ok := cfg.FindAgent("claude"); !ok || a.Role != RoleCode || a.Mode != ModeStream {
		t.Fatalf("expected claude agent with role=code mode=stream, got %+v (ok=%v)", a, ok)
	}
	if a, ok := cfg.FindAgent("agy"); !ok || a.Role != RoleCode || a.Mode != ModeInteractive {
		t.Fatalf("expected agy agent with role=code mode=interactive, got %+v (ok=%v)", a, ok)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	tmp := t.TempDir()

	t.Run("invalid submit_key", func(t *testing.T) {
		badPath := filepath.Join(tmp, "bad_submit.toml")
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
	})

	t.Run("invalid agent mode", func(t *testing.T) {
		badPath := filepath.Join(tmp, "bad_mode.toml")
		content := `
[[agents]]
name = "a"
role = "code"
mode = "teleport"
command = "echo"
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
command = "echo"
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
