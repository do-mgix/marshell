package main

import (
	"strings"
	"testing"
)

func TestShellInitScript(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish"} {
		script, err := shellInitScript(sh)
		if err != nil {
			t.Fatalf("shellInitScript(%q) unexpected error: %v", sh, err)
		}
		if !strings.Contains(script, "-cwd-file") || !strings.Contains(script, "builtin cd --") {
			t.Fatalf("shellInitScript(%q) missing expected cd integration:\n%s", sh, script)
		}
	}

	if _, err := shellInitScript("cmd.exe"); err == nil {
		t.Fatal("expected error for unsupported shell")
	}
}
