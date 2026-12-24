package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const maxHistoryEntries = 50

// DirCandidate representa um diretório listado no picker Telescope (:dir / Ctrl+p).
type DirCandidate struct {
	Path string
	Tag  string // "fav" | "recent" | "sub" | "parent"
}

// DirHistory persiste o histórico recente de diretórios visitados em JSON.
type DirHistory struct {
	path string
	dirs []string
}

func NewDirHistory(filePath string) *DirHistory {
	h := &DirHistory{path: filePath}
	h.load()
	return h
}

func (h *DirHistory) load() {
	data, err := os.ReadFile(h.path)
	if err != nil {
		return
	}
	var dirs []string
	if err := json.Unmarshal(data, &dirs); err == nil {
		h.dirs = dirs
	}
}

func (h *DirHistory) List() []string {
	out := make([]string, len(h.dirs))
	copy(out, h.dirs)
	return out
}

func (h *DirHistory) Record(dir string) error {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return nil
	}

	next := make([]string, 0, len(h.dirs)+1)
	next = append(next, dir)
	for _, existing := range h.dirs {
		if filepath.Clean(existing) == dir {
			continue
		}
		next = append(next, existing)
		if len(next) >= maxHistoryEntries {
			break
		}
	}
	h.dirs = next

	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(h.dirs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(h.path, data, 0o644)
}

// CollectDirectoryCandidates combina favoritos, histórico recente, subdiretórios
// do diretório atual e o diretório pai, sem duplicatas e mantendo apenas diretórios existentes.
func CollectDirectoryCandidates(favorites, recent []string, currentDir string) []DirCandidate {
	seen := make(map[string]struct{})
	var out []DirCandidate

	addIfDir := func(p, tag string) {
		p = filepath.Clean(strings.TrimSpace(p))
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		info, err := os.Stat(p)
		if err != nil || !info.IsDir() {
			return
		}
		seen[p] = struct{}{}
		out = append(out, DirCandidate{Path: p, Tag: tag})
	}

	for _, f := range favorites {
		addIfDir(f, "fav")
	}
	for _, r := range recent {
		addIfDir(r, "recent")
	}

	if currentDir != "" {
		currentDir = filepath.Clean(currentDir)
		parent := filepath.Dir(currentDir)
		if parent != currentDir {
			addIfDir(parent, "parent")
		}

		if entries, err := os.ReadDir(currentDir); err == nil {
			var subs []string
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
					continue
				}
				subs = append(subs, filepath.Join(currentDir, name))
			}
			sort.Strings(subs)
			for _, sub := range subs {
				addIfDir(sub, "sub")
			}
		}
	}

	return out
}
