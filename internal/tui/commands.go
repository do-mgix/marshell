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
	CmdHelp     CommandKind = "help"
	CmdQuit     CommandKind = "quit"
)

// Command representa um comando determinístico do modo : já validado.
type Command struct {
	Kind          CommandKind
	Raw           string
	ShellCmd      string
	DirPath       string
	AgentName     string
	FilePath      string
	SessionAction string // "new" | "list" | "load" | "title"
	SessionID     string
	SessionName   string
	SessionTitle  string
}

// ParseCommand analisa deterministicamente uma linha de comando do modo : (com ou sem prefixo ':').
func ParseCommand(input string) (Command, error) {
	raw := strings.TrimSpace(input)
	raw = strings.TrimPrefix(raw, ":")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Command{}, errors.New("comando vazio")
	}

	// Caso especial: :!<cmd> ou :! <cmd> preserva exatamente a linha de shell.
	if strings.HasPrefix(raw, "!") {
		shellCmd := strings.TrimSpace(raw[1:])
		if shellCmd == "" {
			return Command{}, errors.New("uso: :! <comando>")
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
			return Command{}, fmt.Errorf(":%s não aceita argumentos", name)
		}
		return Command{Kind: CmdQuit, Raw: raw}, nil

	case "h", "help":
		return Command{Kind: CmdHelp, Raw: raw}, nil

	case "dir":
		if len(args) > 1 {
			return Command{}, errors.New("uso: :dir [caminho]")
		}
		cmd := Command{Kind: CmdDir, Raw: raw}
		if len(args) == 1 {
			cmd.DirPath = args[0]
		}
		return cmd, nil

	case "agent":
		if len(args) > 1 {
			return Command{}, errors.New("uso: :agent [nome]")
		}
		cmd := Command{Kind: CmdAgent, Raw: raw}
		if len(args) == 1 {
			cmd.AgentName = args[0]
		}
		return cmd, nil

	case "dispatch":
		if len(args) < 1 || len(args) > 2 {
			return Command{}, errors.New("uso: :dispatch <agente> [caminho/arquivo.md]")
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
			return Command{}, errors.New("uso: :reset")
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
				return Command{}, errors.New("uso: :session list")
			}
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "list",
			}, nil
		case "load":
			if len(args) != 2 {
				return Command{}, errors.New("uso: :session load <id>")
			}
			return Command{
				Kind:          CmdSession,
				Raw:           raw,
				SessionAction: "load",
				SessionID:     args[1],
			}, nil
		case "title", "rename":
			if len(args) < 2 {
				return Command{}, errors.New("uso: :session title <título>")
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
			return Command{}, errors.New("uso: :view [arquivo.md]")
		}
		cmd := Command{Kind: CmdView, Raw: raw}
		if len(args) == 1 {
			cmd.FilePath = args[0]
		}
		return cmd, nil

	default:
		return Command{}, fmt.Errorf("comando desconhecido: :%s", name)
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
