package tui

import (
	"errors"
	"fmt"
	"strings"
)

type CommandKind string

const (
	CmdShell    CommandKind = "shell"
	CmdDir      CommandKind = "dir"
	CmdAgent    CommandKind = "agent"
	CmdDispatch CommandKind = "dispatch"
	CmdReset    CommandKind = "reset"
	CmdSession  CommandKind = "session"
	CmdView     CommandKind = "view"
	CmdVista    CommandKind = "vista"
	CmdHelp     CommandKind = "help"
	CmdQuit     CommandKind = "quit"
)

// CommandSpec descreve um comando do modo `/` para o autocompletion e para o `/?` / `/help`.
type CommandSpec struct {
	Name        string // texto sem a barra inicial (ex: "dir", "session new", "?")
	Insert      string // texto inserido ao completar com Tab (com espaço final se espera argumento)
	Usage       string // forma de uso exibida no /help e autocomplete
	Description string // descrição curta exibida ao usuário
	NeedsArg    bool   // indica se o comando exige argumento antes de executar
}

// AllCommandSpecs retorna a lista canônica de todos os comandos disponíveis no modo `/`.
func AllCommandSpecs() []CommandSpec {
	return []CommandSpec{
		{Name: "?", Insert: "?", Usage: "/?", Description: "Exibe a ajuda com todos os comandos de /"},
		{Name: "help", Insert: "help", Usage: "/help", Description: "Exibe a ajuda completa (alias: /h, /?)"},
		{Name: "h", Insert: "h", Usage: "/h", Description: "Alias curto para /help"},
		{Name: "dir", Insert: "dir", Usage: "/dir [caminho]", Description: "Troca work_dir (sem argumento abre picker Telescope)"},
		{Name: "agent", Insert: "agent", Usage: "/agent [nome] [modelo]", Description: "Alterna agente/modelo ativo (Ctrl+a abre picker com modelos do aichat e agy)"},
		{Name: "dispatch", Insert: "dispatch ", Usage: "/dispatch <agente> [arquivo.md]", Description: "Despacha um .md de pesquisa para um subagente no work_dir", NeedsArg: true},
		{Name: "view", Insert: "view", Usage: "/view [arquivo.md]", Description: "Visualiza um arquivo .md em uma sub-página (alias: /open)"},
		{Name: "open", Insert: "open", Usage: "/open [arquivo.md]", Description: "Alias para /view"},
		{Name: "vista", Insert: "vista", Usage: "/vista [arquivo]", Description: "Abre arquivo (ou última resposta / picker .md) no vista --play (typewriter)"},
		{Name: "vista toggle", Insert: "vista toggle", Usage: "/vista toggle", Description: "Alterna entre vista --static e glamour no viewport atual"},
		{Name: "reset", Insert: "reset", Usage: "/reset", Description: "Rotaciona sessão (agy) ou limpa/arquiva contexto local"},
		{Name: "session", Insert: "session", Usage: "/session", Description: "Abre picker fuzzy de sessões persistidas"},
		{Name: "session list", Insert: "session list", Usage: "/session list", Description: "Lista sessões persistidas no picker fuzzy (atalho: Ctrl+s)"},
		{Name: "session new", Insert: "session new", Usage: "/session new [nome]", Description: "Cria e ativa uma nova sessão JSONL"},
		{Name: "session load", Insert: "session load ", Usage: "/session load <id>", Description: "Carrega diretamente uma sessão pelo ID", NeedsArg: true},
		{Name: "session title", Insert: "session title ", Usage: "/session title <título>", Description: "Define ou altera manualmente o título da sessão ativa", NeedsArg: true},
		{Name: "session rename", Insert: "session rename ", Usage: "/session rename <título>", Description: "Alias para /session title", NeedsArg: true},
		{Name: "!", Insert: "! ", Usage: "/! <cmd>", Description: "Executa comando shell no work_dir (alternativa ao INSERT - CMD)", NeedsArg: true},
		{Name: "quit", Insert: "quit", Usage: "/quit", Description: "Encerra o marshell limpando processos filhos (aliases: /q, /q!)"},
		{Name: "q", Insert: "q", Usage: "/q", Description: "Alias curto para /quit"},
		{Name: "q!", Insert: "q!", Usage: "/q!", Description: "Alias para /quit"},
	}
}

// CompletionItem representa uma sugestão de autocompletion no modo `/`.
type CompletionItem struct {
	Insert      string // texto que preenche m.cmdIn (sem a '/' inicial)
	Label       string // rótulo exibido no menu (ex: "/dir [caminho]")
	Description string // descrição exibida ao lado
	NeedsArg    bool   // se true, Enter preenche em vez de executar incompleto
}

// CompletionContext fornece candidatos dinâmicos da sessão atual para completar argumentos.
type CompletionContext struct {
	Agents        []string
	AgentDescs    map[string]string
	MarkdownFiles []string
	SessionIDs    []string
	SessionTitles map[string]string
	Dirs          []string
}

// CompleteCommand calcula sugestões ordenadas de autocompletion para o texto digitado após `/`.
func CompleteCommand(input string, ctx CompletionContext) []CompletionItem {
	trimmedLeft := strings.TrimLeft(input, " \t")
	trimmedLeft = strings.TrimPrefix(trimmedLeft, "/")
	if strings.HasPrefix(trimmedLeft, "!") {
		// Comandos shell /! usam navegação de histórico do terminal via ↑/↓.
		return nil
	}

	// Autocompletion contextual de argumentos quando já há um espaço após o comando.
	if strings.ContainsAny(trimmedLeft, " \t") {
		if items := completeCommandArgs(trimmedLeft, ctx); len(items) > 0 {
			return items
		}
	}

	q := strings.ToLower(strings.TrimSpace(trimmedLeft))
	specs := AllCommandSpecs()
	var prefixMatches []CompletionItem
	var subMatches []CompletionItem

	for _, sp := range specs {
		item := CompletionItem{
			Insert:      sp.Insert,
			Label:       sp.Usage,
			Description: sp.Description,
			NeedsArg:    sp.NeedsArg,
		}
		if q == "" {
			// Quando vazio, evita poluir com aliases redundantes no topo.
			if sp.Name == "h" || sp.Name == "open" || sp.Name == "q" || sp.Name == "q!" || sp.Name == "session rename" {
				continue
			}
			prefixMatches = append(prefixMatches, item)
			continue
		}
		nameLower := strings.ToLower(sp.Name)
		if strings.HasPrefix(nameLower, q) {
			prefixMatches = append(prefixMatches, item)
		} else if strings.Contains(nameLower, q) {
			subMatches = append(subMatches, item)
		}
	}
	return append(prefixMatches, subMatches...)
}

func completeCommandArgs(raw string, ctx CompletionContext) []CompletionItem {
	hasTrailingSpace := strings.HasSuffix(raw, " ") || strings.HasSuffix(raw, "\t")
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	cmd := strings.ToLower(fields[0])

	switch cmd {
	case "agent":
		if len(fields) == 1 || (len(fields) == 2 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 2 {
				prefix = strings.ToLower(fields[1])
			}
			return filterArgItems("agent ", prefix, ctx.Agents, ctx.AgentDescs, false)
		}

	case "dispatch":
		if len(fields) == 1 || (len(fields) == 2 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 2 {
				prefix = strings.ToLower(fields[1])
			}
			return filterArgItems("dispatch ", prefix, ctx.Agents, ctx.AgentDescs, false)
		}
		if (len(fields) == 2 && hasTrailingSpace) || (len(fields) == 3 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 3 {
				prefix = strings.ToLower(fields[2])
			}
			return filterArgItems("dispatch "+fields[1]+" ", prefix, ctx.MarkdownFiles, nil, true)
		}

	case "view", "open":
		if len(fields) == 1 || (len(fields) == 2 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 2 {
				prefix = strings.ToLower(fields[1])
			}
			return filterArgItems(cmd+" ", prefix, ctx.MarkdownFiles, nil, true)
		}

	case "vista":
		if len(fields) == 1 || (len(fields) == 2 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 2 {
				prefix = strings.ToLower(fields[1])
			}
			cands := append([]string{"toggle"}, ctx.MarkdownFiles...)
			descs := map[string]string{"toggle": "Alterna entre vista --static e glamour no viewport"}
			return filterArgItems("vista ", prefix, cands, descs, true)
		}

	case "dir":
		if len(fields) == 1 || (len(fields) == 2 && !hasTrailingSpace) {
			prefix := ""
			if len(fields) == 2 {
				prefix = strings.ToLower(fields[1])
			}
			return filterArgItems("dir ", prefix, ctx.Dirs, nil, true)
		}

	case "session":
		if len(fields) >= 2 && strings.ToLower(fields[1]) == "load" {
			if (len(fields) == 2 && hasTrailingSpace) || (len(fields) == 3 && !hasTrailingSpace) {
				prefix := ""
				if len(fields) == 3 {
					prefix = strings.ToLower(fields[2])
				}
				return filterArgItems("session load ", prefix, ctx.SessionIDs, ctx.SessionTitles, false)
			}
		}
	}
	return nil
}

func filterArgItems(basePrefix, argPrefix string, candidates []string, descs map[string]string, quoteIfSpace bool) []CompletionItem {
	var prefMatches []CompletionItem
	var subMatches []CompletionItem
	for _, c := range candidates {
		cLower := strings.ToLower(c)
		desc := ""
		if descs != nil {
			desc = descs[c]
		}
		descLower := strings.ToLower(desc)
		insertVal := c
		if quoteIfSpace && strings.ContainsAny(c, " \t") {
			insertVal = fmt.Sprintf("%q", c)
		}
		item := CompletionItem{
			Insert:      basePrefix + insertVal,
			Label:       "/" + basePrefix + c,
			Description: desc,
		}
		if argPrefix == "" || strings.HasPrefix(cLower, argPrefix) {
			prefMatches = append(prefMatches, item)
		} else if strings.Contains(cLower, argPrefix) || (desc != "" && strings.Contains(descLower, argPrefix)) {
			subMatches = append(subMatches, item)
		}
	}
	return append(prefMatches, subMatches...)
}

// Command representa um comando determinístico do modo `/` já validado.
type Command struct {
	Kind          CommandKind
	Raw           string
	ShellCmd      string
	DirPath       string
	AgentName     string
	AgentModel    string
	FilePath      string
	VistaToggle   bool
	SessionAction string // "new" | "list" | "load" | "title"
	SessionID     string
	SessionName   string
	SessionTitle  string
}

// ParseCommand analisa deterministicamente uma linha de comando do modo `/` (com ou sem prefixo '/' ou ':').
func ParseCommand(input string) (Command, error) {
	raw := strings.TrimSpace(input)
	raw = strings.TrimPrefix(raw, "/")
	raw = strings.TrimPrefix(raw, ":")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Command{}, errors.New("comando vazio")
	}

	// Caso especial: /!<cmd> ou /! <cmd> preserva exatamente a linha de shell.
	if strings.HasPrefix(raw, "!") {
		shellCmd := strings.TrimSpace(raw[1:])
		if shellCmd == "" {
			return Command{}, errors.New("uso: /! <comando>")
		}
		return Command{
			Kind:     CmdShell,
			Raw:      raw,
			ShellCmd: shellCmd,
		}, nil
	}

	tokens, err := splitArgs(raw)
	if err != nil {
		return Command{}, err
	}
	if len(tokens) == 0 {
		return Command{}, errors.New("comando vazio")
	}

	name := strings.ToLower(tokens[0])
	args := tokens[1:]

	switch name {
	case "q", "quit", "q!":
		if len(args) > 0 {
			return Command{}, fmt.Errorf("/%s não aceita argumentos", name)
		}
		return Command{Kind: CmdQuit, Raw: raw}, nil

	case "?", "h", "help":
		return Command{Kind: CmdHelp, Raw: raw}, nil

	case "dir":
		if len(args) > 1 {
			return Command{}, errors.New("uso: /dir [caminho]")
		}
		cmd := Command{Kind: CmdDir, Raw: raw}
		if len(args) == 1 {
			cmd.DirPath = args[0]
		}
		return cmd, nil

	case "agent":
		if len(args) > 2 {
			return Command{}, errors.New("uso: /agent [nome] [modelo]")
		}
		cmd := Command{Kind: CmdAgent, Raw: raw}
		if len(args) >= 1 {
			cmd.AgentName = args[0]
		}
		if len(args) == 2 {
			cmd.AgentModel = args[1]
		}
		return cmd, nil

	case "dispatch":
		if len(args) < 1 || len(args) > 2 {
			return Command{}, errors.New("uso: /dispatch <agente> [caminho/arquivo.md]")
		}
		cmd := Command{
			Kind:      CmdDispatch,
			Raw:       raw,
			AgentName: args[0],
		}
		if len(args) == 2 {
			cmd.FilePath = args[1]
		}
		return cmd, nil

	case "reset":
		if len(args) > 0 {
			return Command{}, errors.New("uso: /reset")
		}
		return Command{Kind: CmdReset, Raw: raw}, nil

	case "session":
		if len(args) == 0 {
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "list",
			}, nil
		}
		sub := strings.ToLower(args[0])
		switch sub {
		case "new":
			cmd := Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "new",
			}
			if len(args) >= 2 {
				cmd.SessionName = strings.Join(args[1:], " ")
			}
			return cmd, nil
		case "list":
			if len(args) > 1 {
				return Command{}, errors.New("uso: /session list")
			}
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "list",
			}, nil
		case "load":
			if len(args) != 2 {
				return Command{}, errors.New("uso: /session load <id>")
			}
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "load",
				SessionID:     args[1],
			}, nil
		case "title", "rename":
			if len(args) < 2 {
				return Command{}, errors.New("uso: /session title <título>")
			}
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "title",
				SessionTitle:  strings.Join(args[1:], " "),
			}, nil
		default:
			return Command{}, fmt.Errorf("subcomando de sessão desconhecido %q (use new, list, load <id> ou title <título>)", sub)
		}

	case "view", "open":
		if len(args) > 1 {
			return Command{}, errors.New("uso: /view [arquivo.md]")
		}
		cmd := Command{Kind: CmdView, Raw: raw}
		if len(args) == 1 {
			cmd.FilePath = args[0]
		}
		return cmd, nil

	case "vista":
		if len(args) > 1 {
			return Command{}, errors.New("uso: /vista [caminho/arquivo | toggle]")
		}
		cmd := Command{Kind: CmdVista, Raw: raw}
		if len(args) == 1 {
			if strings.EqualFold(args[0], "toggle") {
				cmd.VistaToggle = true
			} else {
				cmd.FilePath = args[0]
			}
		}
		return cmd, nil

	default:
		return Command{}, fmt.Errorf("comando desconhecido: /%s (use /? para ajuda)", name)
	}
}

// splitArgs divide argumentos respeitando aspas simples, duplas e escapes básicos.
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	var quote rune
	inToken := false
	escaped := false

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '\'', '"':
			quote = r
			inToken = true
		case ' ', '\t':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteRune(r)
			inToken = true
		}
	}

	if escaped {
		return nil, errors.New("escape incompleto no final do comando")
	}
	if quote != 0 {
		return nil, errors.New("aspas não fechadas no comando")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}
