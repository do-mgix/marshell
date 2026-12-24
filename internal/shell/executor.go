package shell

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// Chunk representa um fragmento de saída em texto puro de um comando :!cmd.
type Chunk struct {
	Text     string
	Done     bool
	ExitCode int
	Duration time.Duration
	Err      error
}

// Executor executa comandos de shell determinísticos via `sh -c` com isolamento
// de process group para garantir encerramento limpo (SIGTERM -> SIGKILL) ao cancelar.
type Executor struct {
	gracefulTimeout time.Duration
}

func NewExecutor() *Executor {
	return &Executor{gracefulTimeout: 400 * time.Millisecond}
}

// RunStream executa command em dir usando `sh -c` e envia stdout+stderr em texto puro pelo canal.
func (e *Executor) RunStream(ctx context.Context, dir, command string) (<-chan Chunk, error) {
	if command == "" {
		return nil, errors.New("comando shell vazio")
	}

	cmd := exec.Command("sh", "-c", command)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	start := time.Now()
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return nil, fmt.Errorf("iniciar shell: %w", err)
	}

	// Goroutine dedicada para encerrar todo o process group (SIGTERM -> timeout -> SIGKILL).
	doneWait := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				pid := cmd.Process.Pid
				_ = syscall.Kill(-pid, syscall.SIGTERM)
				timeout := e.gracefulTimeout
				if timeout <= 0 {
					timeout = 400 * time.Millisecond
				}
				timer := time.NewTimer(timeout)
				defer timer.Stop()
				select {
				case <-doneWait:
				case <-timer.C:
					_ = syscall.Kill(-pid, syscall.SIGKILL)
				}
			}
		case <-doneWait:
		}
	}()

	// Fecha a ponta de escrita do pipe assim que o processo termina.
	waitErrCh := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		close(doneWait)
		_ = pw.Close()
		waitErrCh <- err
	}()

	ch := make(chan Chunk, 64)
	go func() {
		defer close(ch)
		defer pr.Close()

		reader := bufio.NewReaderSize(pr, 8192)
		buf := make([]byte, 4096)
		for {
			n, err := reader.Read(buf)
			if n > 0 {
				ch <- Chunk{Text: string(buf[:n])}
			}
			if err != nil {
				break
			}
		}

		waitErr := <-waitErrCh
		exitCode := 0
		if waitErr != nil {
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				exitCode = ee.ExitCode()
			} else if ctx.Err() != nil {
				exitCode = -1
			} else {
				exitCode = 1
			}
		}
		if ctx.Err() != nil {
			waitErr = ctx.Err()
		}

		ch <- Chunk{
			Done:     true,
			ExitCode: exitCode,
			Duration: time.Since(start),
			Err:      waitErr,
		}
	}()

	return ch, nil
}
