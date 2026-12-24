package agent

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ModelOption representa um modelo descoberto dinamicamente de um CLI (aichat / agy).
type ModelOption struct {
	ID      string
	Display string
}

// DiscoverModels consulta os modelos disponíveis no CLI informado:
//   - aichat -> `aichat --list-models`
//   - agy    -> `agy models`
func DiscoverModels(ctx context.Context, command string) ([]ModelOption, error) {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	if base != "aichat" && base != "agy" {
		return nil, nil
	}

	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
	}

	var cmd *exec.Cmd
	switch base {
	case "aichat":
		cmd = exec.CommandContext(ctx, command, "--list-models")
	case "agy":
		cmd = exec.CommandContext(ctx, command, "models")
	}

	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, err
	}

	switch base {
	case "aichat":
		return ParseAichatModelsOutput(stdout.String()), nil
	case "agy":
		return ParseAgyModelsOutput(stdout.String()), nil
	default:
		return nil, nil
	}
}

// ParseAichatModelsOutput interpreta a saída linha-a-linha de `aichat --list-models`.
func ParseAichatModelsOutput(output string) []ModelOption {
	var models []ModelOption
	seen := make(map[string]struct{})
	sc := bufio.NewScanner(strings.NewReader(output))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if _, dup := seen[line]; dup {
			continue
		}
		seen[line] = struct{}{}
		models = append(models, ModelOption{
			ID:      line,
			Display: line,
		})
	}
	return models
}

// ParseAgyModelsOutput interpreta a saída de `agy models` (`<id>\t<Display Name>`).
func ParseAgyModelsOutput(output string) []ModelOption {
	var models []ModelOption
	seen := make(map[string]struct{})
	sc := bufio.NewScanner(strings.NewReader(output))
	for sc.Scan() {
		raw := sc.Text()
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "fetching ") {
			continue
		}
		parts := strings.SplitN(raw, "\t", 2)
		if len(parts) < 2 {
			continue
		}
		id := strings.TrimSpace(parts[0])
		display := strings.TrimSpace(parts[1])
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		if display == "" {
			display = id
		}
		models = append(models, ModelOption{
			ID:      id,
			Display: display,
		})
	}
	return models
}
