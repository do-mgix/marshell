package agent

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

type PersistentEventType string

const (
	PersistentEventInit     PersistentEventType = "init"
	PersistentEventChunk    PersistentEventType = "chunk"
	PersistentEventTurnDone PersistentEventType = "turn_done"
	PersistentEventErr      PersistentEventType = "err"
	PersistentEventExit     PersistentEventType = "exit"
)

// PersistentEvent representa um evento emitido por um processo de agente persistente em segundo plano.
type PersistentEvent struct {
	Type           PersistentEventType
	Text           string
	FullResponse   string
	ConversationID string
	Err            error
}

// PersistentSession mantém um processo CLI (ex: `agy --input-format stream-json --output-format stream-json -p ""`)
// vivo em segundo plano para múltiplos turnos na mesma conversa até ser fechado via Close().
type PersistentSession struct {
	agentName       string
	dir             string
	cmd             *exec.Cmd
	stdin           io.WriteCloser
	events          chan PersistentEvent
	done            chan struct{}
	gracefulTimeout time.Duration

	mu     sync.Mutex
	closed bool
}

type streamJSONInput struct {
	Event   string               `json:"event"`
	Message streamJSONUserRecord `json:"message"`
}

type streamJSONUserRecord struct {
	Content string `json:"content"`
}

type streamJSONEnvelope struct {
	Event          string `json:"event"`
	ConversationID string `json:"conversation_id"`
	StepUpdate     *struct {
		ConversationID string `json:"conversation_id"`
		State          string `json:"state"`
		StepType       string `json:"step_type"`
		TextDelta      string `json:"text_delta"`
	} `json:"step_update"`
	Result *struct {
		ConversationID string `json:"conversation_id"`
		Status         string `json:"status"`
		Response       string `json:"response"`
		Error          string `json:"error"`
	} `json:"result"`
}

// Events retorna o canal de eventos contínuos da sessão persistente.
func (p *PersistentSession) Events() <-chan PersistentEvent {
	return p.events
}

// Alive indica se o processo persistente ainda está aberto e aceitando novos turnos.
func (p *PersistentSession) Alive() bool {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// AgentName retorna o nome do agente associado a esta sessão persistente.
func (p *PersistentSession) AgentName() string {
	return p.agentName
}

// Dir retorna o diretório efetivo em que o processo persistente está rodando.
func (p *PersistentSession) Dir() string {
	return p.dir
}

// SendPrompt envia um novo turno (linha NDJSON) para o processo vivo em segundo plano.
func (p *PersistentSession) SendPrompt(prompt string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return errors.New("sessão persistente do agente já foi encerrada")
	}
	select {
	case <-p.done:
		return errors.New("processo persistente do agente já encerrou")
	default:
	}

	payload, err := json.Marshal(streamJSONInput{
		Event:   "user",
		Message: streamJSONUserRecord{Content: prompt},
	})
	if err != nil {
		return fmt.Errorf("serializar prompt NDJSON: %w", err)
	}
	payload = append(payload, '\n')
	if _, err := p.stdin.Write(payload); err != nil {
		return fmt.Errorf("enviar prompt ao processo persistente %s: %w", p.agentName, err)
	}
	return nil
}

// Close encerra o processo persistente fechando stdin e finalizando seu process group
// (SIGTERM -> timeout -> SIGKILL) sem deixar processos órfãos.
func (p *PersistentSession) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	already := p.closed
	p.closed = true
	stdin := p.stdin
	p.mu.Unlock()

	if !already && stdin != nil {
		_ = stdin.Close()
	}

	select {
	case <-p.done:
		return
	case <-time.After(150 * time.Millisecond):
	}

	terminateProcessGroup(p.cmd.Process, p.done, p.gracefulTimeout)
	select {
	case <-p.done:
	case <-time.After(p.gracefulTimeout + 200*time.Millisecond):
	}
}

func isAgyBinary(command string) bool {
	return filepath.Base(strings.TrimSpace(command)) == "agy"
}

func hasStreamJSONArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == "--input-format" && i+1 < len(args) && args[i+1] == "stream-json" {
			return true
		}
		if args[i] == "--input-format=stream-json" {
			return true
		}
	}
	return false
}

// SupportsPersistent indica se o runner suporta manter o processo vivo em segundo plano
// para múltiplos turnos na mesma conversa (modo pesquisa em streaming com agy ou stream-json).
func (r *CLIRunner) SupportsPersistent() bool {
	if r.Role() != RoleResearch || r.Mode() != ModeStream {
		return false
	}
	return isAgyBinary(r.cfg.Command) || hasStreamJSONArgs(r.cfg.Args)
}

func (r *CLIRunner) buildPersistentArgs(req RunRequest, effectiveDir string) []string {
	if !isAgyBinary(r.cfg.Command) {
		return r.buildArgs(req, effectiveDir)
	}

	var filtered []string
	rawArgs := r.cfg.Args
	for i := 0; i < len(rawArgs); i++ {
		arg := rawArgs[i]
		switch {
		case arg == "-p" || arg == "--print" || arg == "--prompt":
			if i+1 < len(rawArgs) {
				i++ // pula o valor de -p "{{prompt}}"
			}
			continue
		case strings.HasPrefix(arg, "-p=") || strings.HasPrefix(arg, "--print=") || strings.HasPrefix(arg, "--prompt="):
			continue
		case arg == "--input-format" || arg == "--output-format":
			if i+1 < len(rawArgs) {
				i++
			}
			continue
		case strings.HasPrefix(arg, "--input-format=") || strings.HasPrefix(arg, "--output-format="):
			continue
		case strings.Contains(arg, "{{prompt}}"):
			continue
		}
		filtered = append(filtered, arg)
	}

	expanded := ExpandArgs(filtered, req, effectiveDir, r.cfg.Model)
	var out []string
	if r.cfg.DangerouslySkipPerms && supportsSkipPermsBinary(r.cfg.Command) && !templatesMentionSkipPerms(filtered) {
		out = append(out, "--dangerously-skip-permissions")
	}
	if r.cfg.Model != "" && !templatesMentionModel(filtered) {
		out = append(out, "--model", r.cfg.Model)
	}
	out = append(out, expanded...)
	out = append(out, "--input-format", "stream-json", "--output-format", "stream-json", "-p", "")
	return out
}

// StartPersistent inicia um processo persistente do subagente de pesquisa em segundo plano.
func (r *CLIRunner) StartPersistent(req RunRequest) (*PersistentSession, error) {
	if strings.TrimSpace(r.cfg.Command) == "" {
		return nil, fmt.Errorf("agente %q sem comando configurado", r.cfg.Name)
	}

	effectiveDir := r.ResolveDir(req)
	if req.ContextFile != "" {
		_ = os.MkdirAll(filepath.Dir(req.ContextFile), 0o755)
	}
	if effectiveDir != "" {
		if info, err := os.Stat(effectiveDir); err != nil || !info.IsDir() {
			if r.Role() == RoleResearch {
				if mkErr := os.MkdirAll(effectiveDir, 0o755); mkErr != nil {
					return nil, fmt.Errorf("criar research_dir %s: %w", effectiveDir, mkErr)
				}
			} else {
				return nil, fmt.Errorf("diretório de trabalho inválido: %s", effectiveDir)
			}
		}
	}

	args := r.buildPersistentArgs(req, effectiveDir)
	cmd := exec.Command(r.cfg.Command, args...)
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
	if r.cfg.Model != "" {
		cmd.Env = append(cmd.Env, "MARSHELL_MODEL="+r.cfg.Model)
	}
	if r.cfg.DangerouslySkipPerms {
		cmd.Env = append(cmd.Env, "MARSHELL_YOLO=1", "MARSHELL_DANGEROUSLY_SKIP_PERMISSIONS=1")
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("criar stdin pipe para %s: %w", r.cfg.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("criar stdout pipe para %s: %w", r.cfg.Name, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("criar stderr pipe para %s: %w", r.cfg.Name, err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("iniciar agente persistente %s (%s): %w", r.cfg.Name, r.cfg.Command, err)
	}

	ps := &PersistentSession{
		agentName:       r.cfg.Name,
		dir:             effectiveDir,
		cmd:             cmd,
		stdin:           stdin,
		events:          make(chan PersistentEvent, 64),
		done:            make(chan struct{}),
		gracefulTimeout: r.gracefulTimeout,
	}

	// Drena stderr em segundo plano para nunca bloquear o processo filho.
	var stderrMu sync.Mutex
	var stderrBuf strings.Builder
	var stderrWG sync.WaitGroup
	stderrWG.Add(1)
	go func() {
		defer stderrWG.Done()
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 8*1024), 512*1024)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			stderrMu.Lock()
			if stderrBuf.Len() < 4096 {
				if stderrBuf.Len() > 0 {
					stderrBuf.WriteByte('\n')
				}
				stderrBuf.WriteString(line)
			}
			stderrMu.Unlock()
		}
	}()

	go func() {
		defer close(ps.done)
		defer close(ps.events)

		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var env streamJSONEnvelope
			if err := json.Unmarshal([]byte(line), &env); err != nil {
				// Fallback para linhas não-JSON eventuais.
				ps.events <- PersistentEvent{Type: PersistentEventChunk, Text: line + "\n"}
				continue
			}

			switch env.Event {
			case "init":
				ps.events <- PersistentEvent{
					Type:           PersistentEventInit,
					ConversationID: env.ConversationID,
				}
			case "step_update":
				if env.StepUpdate != nil && env.StepUpdate.TextDelta != "" {
					ps.events <- PersistentEvent{
						Type:           PersistentEventChunk,
						Text:           env.StepUpdate.TextDelta,
						ConversationID: env.StepUpdate.ConversationID,
					}
				}
			case "result":
				if env.Result != nil {
					if strings.EqualFold(env.Result.Status, "ERROR") || env.Result.Error != "" {
						errText := env.Result.Error
						if errText == "" {
							errText = "erro no turno do agente"
						}
						ps.events <- PersistentEvent{
							Type:           PersistentEventErr,
							Err:            errors.New(errText),
							ConversationID: env.Result.ConversationID,
						}
					}
					ps.events <- PersistentEvent{
						Type:           PersistentEventTurnDone,
						FullResponse:   env.Result.Response,
						ConversationID: env.Result.ConversationID,
					}
				}
			}
		}

		stderrWG.Wait()
		waitErr := cmd.Wait()
		ps.mu.Lock()
		wasClosed := ps.closed
		ps.closed = true
		ps.mu.Unlock()

		var exitErr error
		if !wasClosed && waitErr != nil {
			stderrMu.Lock()
			errDetail := strings.TrimSpace(stderrBuf.String())
			stderrMu.Unlock()
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				if errDetail != "" {
					exitErr = fmt.Errorf("agente %s encerrou com código %d: %s", r.cfg.Name, ee.ExitCode(), errDetail)
				} else {
					exitErr = fmt.Errorf("agente %s encerrou com código %d", r.cfg.Name, ee.ExitCode())
				}
			} else {
				exitErr = waitErr
			}
		}
		ps.events <- PersistentEvent{Type: PersistentEventExit, Err: exitErr}
	}()

	return ps, nil
}
