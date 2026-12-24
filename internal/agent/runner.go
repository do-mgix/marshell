package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"marshell/internal/config"
)

type Role string

const (
	RoleResearch Role = config.RoleResearch
	RoleCode     Role = config.RoleCode
)

// StreamChunk representa um bloco de saída em streaming vindo de um subagente.
type StreamChunk struct {
	Text string
	Err  error
	Done bool
}

// RunRequest contém o contexto de execução passado ao AgentRunner.
type RunRequest struct {
	Prompt      string
	Dir         string
	ContextFile string
	SpecFile    string
}

// AgentRunner abstrai qualquer subagente (CLI local, adaptador futuro, etc.).
type AgentRunner interface {
	Name() string
	Role() Role
	Run(ctx context.Context, req RunRequest) (<-chan StreamChunk, error)
}

// CLIRunner implementa AgentRunner invocando um binário CLI com templates de argumentos.
type CLIRunner struct {
	cfg config.AgentConfig
}

func NewCLIRunner(cfg config.AgentConfig) *CLIRunner {
	return &CLIRunner{cfg: cfg}
}

func (r *CLIRunner) Name() string {
	return r.cfg.Name
}

func (r *CLIRunner) Role() Role {
	return Role(r.cfg.Role)
}

// ExpandArgs substitui os placeholders {{prompt}}, {{context_file}}, {{dir}} e {{spec_file}}.
func ExpandArgs(templates []string, req RunRequest) []string {
	replacer := strings.NewReplacer(
		"{{prompt}}", req.Prompt,
		"{{context_file}}", req.ContextFile,
		"{{dir}}", req.Dir,
		"{{spec_file}}", req.SpecFile,
	)
	out := make([]string, len(templates))
	for i, arg := range templates {
		out[i] = replacer.Replace(arg)
	}
	return out
}

func (r *CLIRunner) Run(ctx context.Context, req RunRequest) (<-chan StreamChunk, error) {
	if r.cfg.Command == "" {
		return nil, fmt.Errorf("agente %q sem comando configurado", r.cfg.Name)
	}

	if req.ContextFile != "" {
		_ = os.MkdirAll(filepath.Dir(req.ContextFile), 0o755)
	}

	if req.Dir != "" {
		if info, err := os.Stat(req.Dir); err != nil || !info.IsDir() {
			if r.Role() == RoleResearch {
				if mkErr := os.MkdirAll(req.Dir, 0o755); mkErr != nil {
					return nil, fmt.Errorf("criar research_dir %s: %w", req.Dir, mkErr)
				}
			} else {
				return nil, fmt.Errorf("diretório de trabalho inválido: %s", req.Dir)
			}
		}
	}

	args := ExpandArgs(r.cfg.Args, req)
	cmd := exec.Command(r.cfg.Command, args...)
	if req.Dir != "" {
		cmd.Dir = req.Dir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		"MARSHELL_AGENT="+r.cfg.Name,
		"MARSHELL_ROLE="+r.cfg.Role,
		"MARSHELL_DIR="+req.Dir,
		"MARSHELL_CONTEXT_FILE="+req.ContextFile,
	)
	if req.SpecFile != "" {
		cmd.Env = append(cmd.Env, "MARSHELL_SPEC_FILE="+req.SpecFile)
	}

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("iniciar agente %s (%s): %w", r.cfg.Name, r.cfg.Command, err)
	}

	doneWait := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-doneWait:
		}
	}()

	waitErrCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		close(doneWait)
		_ = pw.Close()
		waitErrCh <- err
	}()

	ch := make(chan StreamChunk, 64)
	go func() {
		defer close(ch)
		defer pr.Close()

		reader := bufio.NewReaderSize(pr, 8192)
		buf := make([]byte, 4096)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				ch <- StreamChunk{Text: string(buf[:n])}
			}
			if err != nil {
				break
			}
		}

		waitErr := <-waitErrCh
		if ctx.Err() != nil {
			waitErr = ctx.Err()
		} else if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				waitErr = fmt.Errorf("agente %s encerrou com código %d", r.cfg.Name, ee.ExitCode())
			}
		}

		ch <- StreamChunk{Done: true, Err: waitErr}
	}()

	return ch, nil
}

var workdirDirectiveRe = regexp.MustCompile(`(?im)^\s*(?:@marshell:workdir|MARSHELL_WORKDIR:|WORK_DIR:)\s+(.+?)\s*$`)

// DetectWorkDirSuggestion extrai uma sugestão explícita de troca de work_dir da saída de um agente.
func DetectWorkDirSuggestion(output string) (string, bool) {
	matches := workdirDirectiveRe.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return "", false
	}
	raw := strings.TrimSpace(matches[len(matches)-1][1])
	raw = strings.Trim(raw, "\"'`")
	if raw == "" {
		return "", false
	}
	return config.ExpandPath(raw), true
}

// NeedsWorkDirConfirm retorna true quando targetDir está fora de currentWorkDir
// (ou seja, não é o próprio diretório nem uma subpasta dele).
func NeedsWorkDirConfirm(currentWorkDir, targetDir string) bool {
	if currentWorkDir == "" || targetDir == "" {
		return true
	}
	cur := filepath.Clean(currentWorkDir)
	tgt := filepath.Clean(targetDir)
	if cur == tgt {
		return false
	}
	rel, err := filepath.Rel(cur, tgt)
	if err != nil {
		return true
	}
	if rel == "." {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return true
	}
	return false
}
