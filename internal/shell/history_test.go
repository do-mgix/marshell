package shell

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBashHistoryLoadAndAppend(t *testing.T) {
	histPath := filepath.Join(t.TempDir(), ".bash_history")
	seed := "#1700000001\ngit status\n#1700000002\ngit status\ngo test ./...\n"
	if err := os.WriteFile(histPath, []byte(seed), 0o600); err != nil {
		t.Fatalf("seed bash history: %v", err)
	}

	got, err := LoadHistory(histPath)
	if err != nil {
		t.Fatalf("LoadHistory error: %v", err)
	}
	if len(got) != 2 || got[0] != "git status" || got[1] != "go test ./..." {
		t.Fatalf("unexpected bash history entries: %+v", got)
	}

	// Duplicata consecutiva não deve ser gravada novamente.
	if err := AppendHistory(histPath, "go test ./..."); err != nil {
		t.Fatalf("AppendHistory dup error: %v", err)
	}
	// Comando com espaço inicial (ignorespace) não deve ser gravado.
	if err := AppendHistory(histPath, " export SECRET=123"); err != nil {
		t.Fatalf("AppendHistory ignorespace error: %v", err)
	}
	// Comando novo deve ser gravado no mesmo arquivo.
	if err := AppendHistory(histPath, "ls -la"); err != nil {
		t.Fatalf("AppendHistory new error: %v", err)
	}

	got2, err := LoadHistory(histPath)
	if err != nil {
		t.Fatalf("LoadHistory reload error: %v", err)
	}
	if len(got2) != 3 || got2[2] != "ls -la" {
		t.Fatalf("unexpected reloaded bash history: %+v", got2)
	}
}

func TestZshAndFishHistoryFormats(t *testing.T) {
	tmp := t.TempDir()

	// Zsh extended history
	zshPath := filepath.Join(tmp, ".zsh_history")
	zshSeed := ": 1700000001:0;git diff\n: 1700000002:0;make build\n"
	if err := os.WriteFile(zshPath, []byte(zshSeed), 0o600); err != nil {
		t.Fatalf("seed zsh history: %v", err)
	}
	if err := AppendHistory(zshPath, "go vet ./..."); err != nil {
		t.Fatalf("AppendHistory zsh error: %v", err)
	}
	zEntries, err := LoadHistory(zshPath)
	if err != nil {
		t.Fatalf("LoadHistory zsh error: %v", err)
	}
	if len(zEntries) != 3 || zEntries[0] != "git diff" || zEntries[2] != "go vet ./..." {
		t.Fatalf("unexpected zsh history: %+v", zEntries)
	}

	// Fish history
	fishPath := filepath.Join(tmp, "fish_history")
	fishSeed := "- cmd: git log -n 5\n  when: 1700000001\n"
	if err := os.WriteFile(fishPath, []byte(fishSeed), 0o600); err != nil {
		t.Fatalf("seed fish history: %v", err)
	}
	if err := AppendHistory(fishPath, "pwd"); err != nil {
		t.Fatalf("AppendHistory fish error: %v", err)
	}
	fEntries, err := LoadHistory(fishPath)
	if err != nil {
		t.Fatalf("LoadHistory fish error: %v", err)
	}
	if len(fEntries) != 2 || fEntries[0] != "git log -n 5" || fEntries[1] != "pwd" {
		t.Fatalf("unexpected fish history: %+v", fEntries)
	}
}
