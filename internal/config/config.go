package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	RoleResearch = "research"
	RoleCode     = "code"

	ModeStream      = "stream"
	ModeInteractive = "interactive"
)

// ExampleConfigTOML é o conteúdo padrão usado para criar ~/.marshell/config.toml
// automaticamente caso o arquivo ainda não exista.
const ExampleConfigTOML = `# Configuração do marshell (~/.marshell/config.toml)
research_dir = "~/.marshell/docs"
submit_key = "enter"
default_agent = "agy-research"

# ATENÇÃO (RISCO): ativa --dangerously-skip-permissions (yolo) para TODOS os agentes suportados.
# dangerously_skip_permissions = false
# yolo = false

[vista]
enabled = true
binary = "vista"
static_args = []
play_args = ["--anim", "typewriter", "--fps", "30"]

favorite_dirs = [
  "~/.marshell/docs",
  "~/projetos",
]

[[agents]]
name = "agy-research"
role = "research"
mode = "stream"
description = "Agente de pesquisa e planejamento em Markdown via agy (~/.marshell/docs)"
command = "agy"
# model = "gemini-4-neon-high"
# dangerously_skip_permissions = false # ou yolo = false (risco: aprova ferramentas sem confirmação)
args = ["-p", "{{prompt}}"]

[[agents]]
name = "agy-code"
role = "code"
mode = "interactive"
description = "Agente de código interativo via agy com TTY dedicado (Dir Y)"
command = "agy"
# model = "gemini-4-neon-high"
# dangerously_skip_permissions = false # ou yolo = false (risco)
args = ["-i", "{{prompt}}"]

[[agents]]
name = "aichat-research"
role = "research"
mode = "stream"
description = "Agente de pesquisa leve via aichat (streaming com sessão por ID)"
command = "aichat"
# model = "gemini:gemini-3.5-flash"
args = ["-s", "{{session_id}}", "--save-session", "{{prompt}}"]

[[agents]]
name = "aichat-code"
role = "code"
mode = "stream"
description = "Agente de código via aichat (não recomendado — sem edição autônoma de arquivos)"
command = "aichat"
# model = "gemini:gemini-3.1-pro-preview"
args = ["-s", "{{session_id}}", "--save-session", "{{prompt}}"]
`

// DefaultResearchInstructionsMD é o GEMINI.md mínimo criado em research_dir (~/.marshell/docs)
// caso ainda não exista, restringindo o agy ao papel de Agente de Pesquisa.
const DefaultResearchInstructionsMD = `# Modo Pesquisa (marshell — ~/.marshell/docs)

Você está atuando exclusivamente como **Agente de Pesquisa** dentro do diretório de pesquisa (` + "`research_dir`" + `, padrão ` + "`~/.marshell/docs`" + `) do ` + "`marshell`" + `.

## Regras obrigatórias
1. Foque em pesquisa (incluindo pesquisa web quando necessário), síntese técnica, decisões de arquitetura e criação/edição de arquivos ` + "`.md`" + ` (planos, specs, RFCs e notas) **dentro deste diretório**.
2. **Nunca edite código de projetos** fora deste diretório (` + "`research_dir`" + `). O caminho real do projeto atual está em ` + "`MARSHELL_WORK_DIR`" + `, e a implementação será despachada separadamente pelo usuário via ` + "`:dispatch`" + ` para um agente de código.
3. Ao produzir planos ou especificações acionáveis, salve em arquivos ` + "`.md`" + ` claros e autocontidos neste diretório.
4. Se identificar que a próxima etapa deve ocorrer em outro diretório de projeto, **não tente mudar o diretório por conta própria**; emita em uma linha isolada:
   ` + "`MARSHELL_SUGGEST_DIR: /caminho/do/projeto`" + `
`

type AgentConfig struct {
	Name                 string   `toml:"name"`
	Role                 string   `toml:"role"`
	Mode                 string   `toml:"mode"`
	Type                 string   `toml:"type"`
	Model                string   `toml:"model"`
	DangerouslySkipPerms bool     `toml:"dangerously_skip_permissions"`
	Yolo                 bool     `toml:"yolo"`
	Description          string   `toml:"description"`
	Command              string   `toml:"command"`
	Args                 []string `toml:"args"`
	ContextPath          string   `toml:"context_path"`
}

type VistaConfig struct {
	Enabled    bool     `toml:"enabled"`
	Binary     string   `toml:"binary"`
	StaticArgs []string `toml:"static_args"`
	PlayArgs   []string `toml:"play_args"`
}

type Config struct {
	ResearchDir          string        `toml:"research_dir"`
	DefaultWorkDir       string        `toml:"default_work_dir"`
	DefaultAgent         string        `toml:"default_agent"`
	SubmitKey            string        `toml:"submit_key"`
	SessionsDir          string        `toml:"sessions_dir"`
	DangerouslySkipPerms bool          `toml:"dangerously_skip_permissions"`
	Yolo                 bool          `toml:"yolo"`
	Vista                VistaConfig   `toml:"vista"`
	FavoriteDirs         []string      `toml:"favorite_dirs"`
	Agents               []AgentConfig `toml:"agents"`
	ConfigPath           string        `toml:"-"`
}

// DefaultDataDir retorna o diretório raiz padrão do marshell (~/.marshell ou $MARSHELL_HOME).
func DefaultDataDir() string {
	if mh := strings.TrimSpace(os.Getenv("MARSHELL_HOME")); mh != "" {
		return ExpandPath(mh)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".marshell"
	}
	return filepath.Join(home, ".marshell")
}

// DefaultConfigPath retorna o caminho padrão do arquivo de configuração (~/.marshell/config.toml).
func DefaultConfigPath() string {
	return filepath.Join(DefaultDataDir(), "config.toml")
}

// DefaultResearchDir retorna o diretório padrão para os arquivos .md de pesquisa (~/.marshell/docs).
func DefaultResearchDir() string {
	return filepath.Join(DefaultDataDir(), "docs")
}

// ExpandPath expande o prefixo ~ para o diretório home do usuário e normaliza o caminho.
func ExpandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return filepath.Clean(p)
}

// EnsureDefaultConfigFile cria ~/.marshell/config.toml com a configuração de exemplo
// caso ainda não exista. Retorna true se o arquivo foi criado agora.
func EnsureDefaultConfigFile(path string) (bool, error) {
	if path == "" {
		path = DefaultConfigPath()
	}
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("criar diretório de configuração: %w", err)
	}
	if err := os.WriteFile(path, []byte(ExampleConfigTOML), 0o644); err != nil {
		return false, fmt.Errorf("gravar configuração padrão: %w", err)
	}
	return true, nil
}

// EnsureResearchInstructions garante a existência de um GEMINI.md mínimo no research_dir
// sem sobrescrever um arquivo já existente.
func EnsureResearchInstructions(researchDir string) (created bool, path string, err error) {
	researchDir = ExpandPath(researchDir)
	if researchDir == "" {
		return false, "", errors.New("research_dir vazio")
	}
	if err := os.MkdirAll(researchDir, 0o755); err != nil {
		return false, "", fmt.Errorf("criar research_dir %s: %w", researchDir, err)
	}
	path = filepath.Join(researchDir, "GEMINI.md")
	if _, statErr := os.Stat(path); statErr == nil {
		return false, path, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return false, path, statErr
	}
	if err := os.WriteFile(path, []byte(DefaultResearchInstructionsMD), 0o644); err != nil {
		return false, path, fmt.Errorf("gravar %s: %w", path, err)
	}
	return true, path, nil
}

// Load carrega o arquivo TOML em path (ou no caminho padrão, criando-o se não existir).
func Load(path string) (*Config, error) {
	useDefault := false
	if path == "" {
		path = DefaultConfigPath()
		useDefault = true
	} else {
		path = ExpandPath(path)
	}

	if useDefault {
		if _, err := EnsureDefaultConfigFile(path); err != nil {
			return nil, err
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ler configuração %s: %w", path, err)
	}

	cfg := &Config{ConfigPath: path}
	if _, err := toml.Decode(string(data), cfg); err != nil {
		return nil, fmt.Errorf("interpretar TOML %s: %w", path, err)
	}

	if err := cfg.normalizeAndValidate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) normalizeAndValidate() error {
	if strings.TrimSpace(c.ResearchDir) == "" {
		c.ResearchDir = DefaultResearchDir()
	}
	c.ResearchDir = ExpandPath(c.ResearchDir)

	if strings.TrimSpace(c.DefaultWorkDir) != "" {
		c.DefaultWorkDir = ExpandPath(c.DefaultWorkDir)
	}

	if strings.TrimSpace(c.SessionsDir) == "" {
		c.SessionsDir = filepath.Join(DefaultDataDir(), "sessions")
	} else {
		c.SessionsDir = ExpandPath(c.SessionsDir)
	}

	c.SubmitKey = strings.ToLower(strings.TrimSpace(c.SubmitKey))
	if c.SubmitKey == "" {
		c.SubmitKey = "enter"
	}
	switch c.SubmitKey {
	case "enter", "ctrl+s", "ctrl+enter":
	default:
		return fmt.Errorf("submit_key inválida %q (use enter, ctrl+s ou ctrl+enter)", c.SubmitKey)
	}

	if strings.TrimSpace(c.Vista.Binary) == "" {
		c.Vista.Binary = "vista"
	} else {
		c.Vista.Binary = ExpandPath(c.Vista.Binary)
	}

	expandedFavs := make([]string, 0, len(c.FavoriteDirs))
	seenFavs := make(map[string]struct{}, len(c.FavoriteDirs))
	for _, d := range c.FavoriteDirs {
		ed := ExpandPath(d)
		if ed == "" {
			continue
		}
		if _, ok := seenFavs[ed]; ok {
			continue
		}
		seenFavs[ed] = struct{}{}
		expandedFavs = append(expandedFavs, ed)
	}
	c.FavoriteDirs = expandedFavs

	if len(c.Agents) == 0 {
		return errors.New("nenhum agente configurado em [[agents]]")
	}

	globalYolo := c.DangerouslySkipPerms || c.Yolo
	c.DangerouslySkipPerms = globalYolo
	c.Yolo = globalYolo

	seenAgents := make(map[string]struct{}, len(c.Agents))
	for i := range c.Agents {
		a := &c.Agents[i]
		if globalYolo || a.DangerouslySkipPerms || a.Yolo {
			a.DangerouslySkipPerms = true
			a.Yolo = true
		}
		a.Name = strings.TrimSpace(a.Name)
		if a.Name == "" {
			return fmt.Errorf("agente #%d sem nome", i+1)
		}
		if _, dup := seenAgents[a.Name]; dup {
			return fmt.Errorf("agente duplicado: %q", a.Name)
		}
		seenAgents[a.Name] = struct{}{}

		a.Role = strings.ToLower(strings.TrimSpace(a.Role))
		if a.Role == "" {
			a.Role = RoleCode
		}
		if a.Role != RoleResearch && a.Role != RoleCode {
			return fmt.Errorf("agente %q possui role inválido %q (use research ou code)", a.Name, a.Role)
		}

		a.Mode = strings.ToLower(strings.TrimSpace(a.Mode))
		if a.Mode == "" {
			a.Mode = ModeStream
		}
		if a.Mode != ModeStream && a.Mode != ModeInteractive {
			return fmt.Errorf("agente %q possui mode inválido %q (use stream ou interactive)", a.Name, a.Mode)
		}

		a.Type = strings.ToLower(strings.TrimSpace(a.Type))
		if a.Type == "" {
			a.Type = "cli"
		}
		if a.Type != "cli" {
			return fmt.Errorf("agente %q possui type não suportado %q (use cli)", a.Name, a.Type)
		}

		a.Model = strings.TrimSpace(a.Model)

		a.Command = strings.TrimSpace(a.Command)
		if a.Command == "" {
			return fmt.Errorf("agente %q sem command configurado", a.Name)
		}

		if strings.TrimSpace(a.ContextPath) != "" {
			a.ContextPath = ExpandPath(a.ContextPath)
		}
	}

	if c.DefaultAgent == "" {
		c.DefaultAgent = c.Agents[0].Name
	} else if _, ok := c.FindAgent(c.DefaultAgent); !ok {
		return fmt.Errorf("default_agent %q não encontrado em [[agents]]", c.DefaultAgent)
	}

	return nil
}

// FindAgent busca um agente pelo nome.
func (c *Config) FindAgent(name string) (*AgentConfig, bool) {
	for i := range c.Agents {
		if c.Agents[i].Name == name {
			return &c.Agents[i], true
		}
	}
	return nil, false
}

// DefaultAgentConfig retorna o agente padrão configurado.
func (c *Config) DefaultAgentConfig() *AgentConfig {
	if a, ok := c.FindAgent(c.DefaultAgent); ok {
		return a
	}
	if len(c.Agents) > 0 {
		return &c.Agents[0]
	}
	return nil
}
