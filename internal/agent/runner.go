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
	"time"

	"marshell/internal/config"
)

type Role string

const (
	RoleResearch Role = config.RoleResearch
	RoleCode     Role = config.RoleCode
)

type Mode string

const (
	ModeStream      Mode = config.ModeStream
	ModeInteractive Mode = config.ModeInteractive
)

type EventType string

const (
	EventChunk EventType = "chunk"
	EventErr   EventType = "err"
	EventDone  EventType = "done"
)

// StreamEvent representa um evento emitido pelo canal de streaming de um subagente.
type StreamEvent struct {
	Type EventType
	Text string
	Err  error
}

// RunRequest contém o contexto de execução passado ao AgentRunner.
type RunRequest struct {
	Prompt      string
	Dir         string // override opcional; se vazio, resolvido por Role (ResearchDir vs WorkDir)
	ResearchDir string // Dir X
	WorkDir     string // Dir Y
	ContextFile string
	SpecFile    string
	SessionID   string
}

// AgentRunner abstrai qualquer subagente (CLI em streaming, persistente em segundo plano ou interativo com TTY).
type AgentRunner interface {
	Name() string
	Role() Role
	Mode() Mode
	SupportsPersistent() bool
	StartPersistent(req RunRequest) (*PersistentSession, error)
	RunStream(ctx context.Context, req RunRequest) (<-chan StreamEvent, error)
	BuildInteractiveCmd(req RunRequest) (*exec.Cmd, error)
}

// CLIRunner implementa AgentRunner invocando um binário CLI com templates de argumentos
// passados diretamente ao exec.Command (sem shell injection).
type CLIRunner struct {
	cfg             config.AgentConfig
	gracefulTimeout time.Duration
}

func NewCLIRunner(cfg config.AgentConfig) *CLIRunner {
	if cfg.Mode == "" {
		cfg.Mode = config.ModeStream
	}
	return &CLIRunner{
		cfg:             cfg,
		gracefulTimeout: 500 * time.Millisecond,
	}
}

func (r *CLIRunner) Name() string {
	return r.cfg.Name
}

func (r *CLIRunner) Role() Role {
	return Role(r.cfg.Role)
}

func (r *CLIRunner) Mode() Mode {
	if r.cfg.Mode == "" {
		return ModeStream
	}
	return Mode(r.cfg.Mode)
}

// ResolveDir escolhe explicitamente o diretório de trabalho do processo:
// em :dispatch (SpecFile != ""), executa no work_dir (Dir Y);
// caso contrário, research_dir (Dir X) para role == "research" e work_dir (Dir Y) para role == "code".
func (r *CLIRunner) ResolveDir(req RunRequest) string {
	if req.SpecFile != "" && req.WorkDir != "" {
		return req.WorkDir
	}
	if r.Role() == RoleResearch {
		if req.ResearchDir != "" {
			return req.ResearchDir
		}
		return req.Dir
	}
	if req.WorkDir != "" {
		return req.WorkDir
	}
	return req.Dir
}

// ExpandArgs substitui de forma segura os placeholders:
// {{prompt}}, {{dir}}, {{research_dir}}, {{work_dir}}, {{context_file}}, {{spec_file}}, {{session_id}} e {{model}}.
func ExpandArgs(templates []string, req RunRequest, effectiveDir, model string) []string {
	if effectiveDir == "" {
		effectiveDir = req.Dir
	}
	replacer := strings.NewReplacer(
		"{{prompt}}", req.Prompt,
		"{{dir}}", effectiveDir,
		"{{research_dir}}", req.ResearchDir,
		"{{work_dir}}", req.WorkDir,
		"{{context_file}}", req.ContextFile,
		"{{spec_file}}", req.SpecFile,
		"{{session_id}}", req.SessionID,
		"{{model}}", model,
	)
	out := make([]string, len(templates))
	for i, arg := range templates {
		out[i] = replacer.Replace(arg)
	}
	return out
}

func templatesMentionModel(templates []string) bool {
	for _, arg := range templates {
		if arg == "--model" || arg == "-m" || strings.HasPrefix(arg, "--model=") || strings.Contains(arg, "{{model}}") {
			return true
		}
	}
	return false
}

func templatesMentionSkipPerms(templates []string) bool {
	for _, arg := range templates {
		if arg == "--dangerously-skip-permissions" {
			return true
		}
	}
	return false
}

func supportsSkipPermsBinary(command string) bool {
	base := strings.ToLower(filepath.Base(strings.TrimSpace(command)))
	return base == "agy" || base == "claude"
}

func (r *CLIRunner) buildArgs(req RunRequest, effectiveDir string) []string {
	expanded := ExpandArgs(r.cfg.Args, req, effectiveDir, r.cfg.Model)
	var prefix []string
	if r.cfg.DangerouslySkipPerms && supportsSkipPermsBinary(r.cfg.Command) && !templatesMentionSkipPerms(r.cfg.Args) {
		prefix = append(prefix, "--dangerously-skip-permissions")
	}
	if r.cfg.Model != "" && !templatesMentionModel(r.cfg.Args) {
		prefix = append(prefix, "--model", r.cfg.Model)
	}
	if len(prefix) > 0 {
		return append(prefix, expanded...)
	}
	return expanded
}

func (r *CLIRunner) prepareCmd(ctx context.Context, req RunRequest) (*exec.Cmd, string, error) {
	if strings.TrimSpace(r.cfg.Command) == "" {
		return nil, "", fmt.Errorf("agente %q sem comando configurado", r.cfg.Name)
	}

	effectiveDir := r.ResolveDir(req)
	if req.ContextFile != "" {
		_ = os.MkdirAll(filepath.Dir(req.ContextFile), 0o755)
	}

	if effectiveDir != "" {
		if info, err := os.Stat(effectiveDir); err != nil || !info.IsDir() {
			if r.Role() == RoleResearch {
				if mkErr := os.MkdirAll(effectiveDir, 0o755); mkErr != nil {
					return nil, "", fmt.Errorf("criar research_dir %s: %w", effectiveDir, mkErr)
				}
			} else {
				return nil, "", fmt.Errorf("diretório de trabalho inválido: %s", effectiveDir)
			}
		}
	}

	args := r.buildArgs(req, effectiveDir)
	var cmd *exec.Cmd
	if ctx != nil {
		cmd = exec.CommandContext(ctx, r.cfg.Command, args...)
	} else {
		cmd = exec.Command(r.cfg.Command, args...)
	}
	if effectiveDir != "" {
		cmd.Dir = effectiveDir
	}
	cmd.Env = append(os.Environ(),
		"MARSHELL_AGENT="+r.cfg.Name,
		"MARSHELL_ROLE="+r.cfg.Role,
		"MARSHELL_MODE="+string(r.Mode()),
		"MARSHELL_DIR="+effectiveDir,
		"MARSHELL_RESEARCH_DIR="+req.ResearchDir,
		"MARSHELL_WORK_DIR="+req.WorkDir,
		"MARSHELL_CONTEXT_FILE="+req.ContextFile,
		"MARSHELL_SESSION_ID="+req.SessionID,
	)
	if req.SpecFile != "" {
		cmd.Env = append(cmd.Env, "MARSHELL_SPEC_FILE="+req.SpecFile)
	}
	if r.cfg.Model != "" {
		cmd.Env = append(cmd.Env, "MARSHELL_MODEL="+r.cfg.Model)
	}
	if r.cfg.DangerouslySkipPerms {
		cmd.Env = append(cmd.Env, "MARSHELL_YOLO=1", "MARSHELL_DANGEROUSLY_SKIP_PERMISSIONS=1")
	}
	return cmd, effectiveDir, nil
}

// BuildInteractiveCmd constrói um *exec.Cmd pronto para entrega de TTY via tea.ExecProcess.
func (r *CLIRunner) BuildInteractiveCmd(req RunRequest) (*exec.Cmd, error) {
	cmd, _, err := r.prepareCmd(nil, req)
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

// RunStream executa o subagente em modo stream, isolado em seu próprio process group,
// capturando stdout e stderr via canal StreamEvent.
func (r *CLIRunner) RunStream(ctx context.Context, req RunRequest) (<-chan StreamEvent, error) {
	cmd, _, err := r.prepareCmd(nil, req)
	if err != nil {
		return nil, err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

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
			terminateProcessGroup(cmd.Process, doneWait, r.gracefulTimeout)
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

	ch := make(chan StreamEvent, 64)
	go func() {
		defer close(ch)
		defer pr.Close()

		reader := bufio.NewReaderSize(pr, 8192)
		buf := make([]byte, 4096)
		for {
			n, readErr := reader.Read(buf)
			if n > 0 {
				ch <- StreamEvent{Type: EventChunk, Text: string(buf[:n])}
			}
			if readErr != nil {
				break
			}
		}

		waitErr := <-waitErrCh
		if ctx.Err() != nil {
			ch <- StreamEvent{Type: EventErr, Err: ctx.Err()}
		} else if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				waitErr = fmt.Errorf("agente %s encerrou com código %d", r.cfg.Name, ee.ExitCode())
			}
			ch <- StreamEvent{Type: EventErr, Err: waitErr}
		}

		ch <- StreamEvent{Type: EventDone}
	}()

	return ch, nil
}

// terminateProcessGroup envia SIGTERM para todo o process group (-pid) e, caso o processo
// ainda esteja vivo após timeout, envia SIGKILL para evitar processos órfãos.
func terminateProcessGroup(proc *os.Process, done <-chan struct{}, timeout time.Duration) {
	if proc == nil {
		return
	}
	pid := proc.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)

	if timeout <= 0 {
		timeout = 500 * time.Millisecond
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-done:
		return
	case <-timer.C:
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

var workdirDirectiveRe = regexp.MustCompile(`(?im)^\s*(?:MARSHELL_SUGGEST_DIR:|@marshell:workdir|MARSHELL_WORKDIR:|WORK_DIR:)\s+(.+?)\s*$`)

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
