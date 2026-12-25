package renderer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"

	"marshell/internal/config"
)

// ErrVistaDisabled indica que o renderizador vista está desativado na sessão/configuração.
var ErrVistaDisabled = errors.New("vista desativado")

// VistaRenderer encapsula a comunicação desacoplada com o binário `vista`
// tanto em modo `--static` (inline no viewport 1/x) quanto em modo `--play` (fullscreen TTY).
type VistaRenderer struct {
	mu         sync.Mutex
	enabled    bool
	binary     string
	staticArgs []string
	playArgs   []string
	timeout    time.Duration

	// Cache simples para evitar re-invocações idênticas (ex: resize/re-render).
	lastWidth  int
	lastHeight int
	lastHash   [32]byte
	lastOut    string
	hasCache   bool
}

func NewVistaRenderer(cfg config.VistaConfig) *VistaRenderer {
	bin := strings.TrimSpace(cfg.Binary)
	if bin == "" {
		bin = "vista"
	}
	return &VistaRenderer{
		enabled:    cfg.Enabled,
		binary:     bin,
		staticArgs: append([]string(nil), cfg.StaticArgs...),
		playArgs:   append([]string(nil), cfg.PlayArgs...),
		timeout:    5 * time.Second,
	}
}

func (v *VistaRenderer) Enabled() bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.enabled
}

func (v *VistaRenderer) SetEnabled(enabled bool) {
	if v == nil {
		return
	}
	v.mu.Lock()
	v.enabled = enabled
	v.hasCache = false
	v.mu.Unlock()
}

func (v *VistaRenderer) Toggle() bool {
	if v == nil {
		return false
	}
	v.mu.Lock()
	v.enabled = !v.enabled
	v.hasCache = false
	state := v.enabled
	v.mu.Unlock()
	return state
}

func (v *VistaRenderer) InvalidateCache() {
	if v == nil {
		return
	}
	v.mu.Lock()
	v.hasCache = false
	v.mu.Unlock()
}

func (v *VistaRenderer) resolveBinary() (string, error) {
	v.mu.Lock()
	bin := v.binary
	v.mu.Unlock()
	if strings.TrimSpace(bin) == "" {
		bin = "vista"
	}
	return exec.LookPath(bin)
}

func argsContainFlag(args []string, flagName string) bool {
	single := "-" + flagName
	double := "--" + flagName
	for _, a := range args {
		if a == single || a == double || strings.HasPrefix(a, single+"=") || strings.HasPrefix(a, double+"=") {
			return true
		}
	}
	return false
}

func (v *VistaRenderer) StaticArgs() []string {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.staticArgs...)
}

// BuildStaticArgs monta os argumentos para `vista --static --width <W> [static_args...]`.
func (v *VistaRenderer) BuildStaticArgs(width int) []string {
	return v.BuildStaticArgsWithHeight(width, 0)
}

// BuildStaticArgsWithHeight monta os argumentos para `vista --static --width <W> [--height <H>] [static_args...]`.
// Quando height > 0, trava a altura do frame no `vista` para exatamente 1 página (sem overflow vertical).
func (v *VistaRenderer) BuildStaticArgsWithHeight(width, height int) []string {
	v.mu.Lock()
	extra := append([]string(nil), v.staticArgs...)
	v.mu.Unlock()

	args := []string{"--static"}
	if width > 0 && !argsContainFlag(extra, "width") {
		args = append(args, "--width", strconv.Itoa(width))
	}
	if height > 0 && !argsContainFlag(extra, "height") {
		args = append(args, "--height", strconv.Itoa(height))
	}
	if !argsContainFlag(extra, "format") {
		args = append(args, "--format", "md")
	}
	if !argsContainFlag(extra, "max-chars") {
		args = append(args, "--max-chars", "0")
	}
	args = append(args, extra...)
	return args
}

// FormatShellOutputAsMarkdown converte a saída de comandos shell (como `ls`, `git status`)
// em Markdown seguro para o `vista`, removendo escapes ANSI e preservando quebras de linha.
func FormatShellOutputAsMarkdown(command, rawOutput string) string {
	plain := ansi.Strip(rawOutput)
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	plain = strings.TrimRight(plain, "\n")
	if strings.TrimSpace(plain) == "" {
		plain = "(sem saída)"
	}

	fence := "```"
	for strings.Contains(plain, fence) {
		fence += "`"
	}

	var sb strings.Builder
	if cmd := strings.TrimSpace(command); cmd != "" {
		sb.WriteString("### $ ")
		sb.WriteString(cmd)
		sb.WriteString("\n\n")
	}
	sb.WriteString(fence)
	sb.WriteString("\n")
	sb.WriteString(plain)
	sb.WriteString("\n")
	sb.WriteString(fence)
	return sb.String()
}

// BuildPlayArgs monta os argumentos para `vista --play [play_args...] <arquivo>`,
// garantindo a animação `typewriter` por padrão caso `--anim` não tenha sido especificado.
func (v *VistaRenderer) BuildPlayArgs(filePath string) []string {
	v.mu.Lock()
	extra := append([]string(nil), v.playArgs...)
	v.mu.Unlock()

	args := []string{"--play"}
	if !argsContainFlag(extra, "anim") {
		args = append(args, "--anim", "typewriter")
	}
	if !argsContainFlag(extra, "fps") && os.Getenv("SSH_CONNECTION") != "" {
		args = append(args, "--fps", "15")
	}
	args = append(args, extra...)
	if filePath != "" {
		args = append(args, filePath)
	}
	return args
}

// RenderStatic envia Markdown via stdin para `vista --static --width <width>` e retorna
// o frame ANSI TrueColor pronto para exibição no viewport do marshell.
func (v *VistaRenderer) RenderStatic(ctx context.Context, markdown string, width int) (string, error) {
	return v.RenderStaticPage(ctx, markdown, width, 0)
}

// RenderStaticPage envia uma única página Markdown via stdin para `vista --static --width <width> --height <height>`,
// travando o frame exatamente na altura do viewport (lazy loading página a página).
func (v *VistaRenderer) RenderStaticPage(ctx context.Context, markdown string, width, height int) (string, error) {
	if v == nil || !v.Enabled() {
		return "", ErrVistaDisabled
	}
	if strings.TrimSpace(markdown) == "" {
		return "", nil
	}
	if width < 20 {
		width = 20
	}
	if height < 0 {
		height = 0
	}

	sum := sha256.Sum256([]byte(markdown))
	v.mu.Lock()
	if v.hasCache && v.lastWidth == width && v.lastHeight == height && v.lastHash == sum {
		out := v.lastOut
		v.mu.Unlock()
		return out, nil
	}
	timeout := v.timeout
	v.mu.Unlock()

	bin, err := v.resolveBinary()
	if err != nil {
		return "", fmt.Errorf("binário vista indisponível: %w", err)
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline && timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	args := v.BuildStaticArgsWithHeight(width, height)
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = strings.NewReader(markdown)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		if errMsg != "" {
			return "", fmt.Errorf("vista --static falhou: %s: %w", errMsg, err)
		}
		return "", fmt.Errorf("vista --static falhou: %w", err)
	}

	rendered := strings.TrimRight(stdout.String(), "\n")
	v.mu.Lock()
	v.lastWidth = width
	v.lastHeight = height
	v.lastHash = sum
	v.lastOut = rendered
	v.hasCache = true
	v.mu.Unlock()
	return rendered, nil
}

// PreparePlayCmd cria um *exec.Cmd pronto para `tea.ExecProcess` abrir um arquivo no `vista --play`.
func (v *VistaRenderer) PreparePlayCmd(filePath string) (*exec.Cmd, error) {
	if v == nil {
		return nil, errors.New("renderizador vista não inicializado")
	}
	bin, err := v.resolveBinary()
	if err != nil {
		return nil, fmt.Errorf("binário vista indisponível: %w", err)
	}
	return exec.Command(bin, v.BuildPlayArgs(filePath)...), nil
}

// PreparePlayContentCmd grava um conteúdo Markdown em arquivo temporário e prepara o comando
// `vista --play --anim typewriter <tmpfile>`. O chamador deve remover tmpPath no callback.
func (v *VistaRenderer) PreparePlayContentCmd(content string) (*exec.Cmd, string, error) {
	if strings.TrimSpace(content) == "" {
		return nil, "", errors.New("conteúdo vazio para reproduzir no vista")
	}
	bin, err := v.resolveBinary()
	if err != nil {
		return nil, "", fmt.Errorf("binário vista indisponível: %w", err)
	}
	tmp, err := os.CreateTemp("", "marshell-vista-*.md")
	if err != nil {
		return nil, "", fmt.Errorf("criar arquivo temporário para vista: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return nil, "", fmt.Errorf("gravar conteúdo para vista: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, "", fmt.Errorf("fechar arquivo temporário para vista: %w", err)
	}
	return exec.Command(bin, v.BuildPlayArgs(tmpPath)...), tmpPath, nil
}
