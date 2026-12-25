package tui

import "testing"

func TestParseCommandValid(t *testing.T) {
	tests := []struct {
		input string
		check func(t *testing.T, cmd Command)
	}{
		{
			input: "/! ls -la | grep .go",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdShell || cmd.ShellCmd != "ls -la | grep .go" {
					t.Fatalf("unexpected shell cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/?",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdHelp {
					t.Fatalf("unexpected /? help cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/help",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdHelp {
					t.Fatalf("unexpected /help cmd: %+v", cmd)
				}
			},
		},
		{
			input: "!git status --short",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdShell || cmd.ShellCmd != "git status --short" {
					t.Fatalf("unexpected shell cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/dir",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdDir || cmd.DirPath != "" {
					t.Fatalf("unexpected dir cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/dir "~/meu projeto"`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdDir || cmd.DirPath != "~/meu projeto" {
					t.Fatalf("unexpected dir cmd with path: %+v", cmd)
				}
			},
		},
		{
			input: "/agent",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdAgent || cmd.AgentName != "" {
					t.Fatalf("unexpected agent cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/agent claude",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdAgent || cmd.AgentName != "claude" || cmd.AgentModel != "" {
					t.Fatalf("unexpected agent cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/agent aichat-research gemini:gemini-3.5-flash",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdAgent || cmd.AgentName != "aichat-research" || cmd.AgentModel != "gemini:gemini-3.5-flash" {
					t.Fatalf("unexpected agent+model cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/dispatch claude",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdDispatch || cmd.AgentName != "claude" || cmd.FilePath != "" {
					t.Fatalf("unexpected dispatch cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/dispatch agy-code "specs/plano v1.md"`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdDispatch || cmd.AgentName != "agy-code" || cmd.FilePath != "specs/plano v1.md" {
					t.Fatalf("unexpected dispatch cmd with file: %+v", cmd)
				}
			},
		},
		{
			input: "/reset",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdReset {
					t.Fatalf("unexpected reset cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/session",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "list" {
					t.Fatalf("unexpected session default cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/session new",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "new" || cmd.SessionName != "" {
					t.Fatalf("unexpected session new cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/session new "sprint-auth"`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "new" || cmd.SessionName != "sprint-auth" {
					t.Fatalf("unexpected session new named cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/session new sprint auth v2`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "new" || cmd.SessionName != "sprint auth v2" {
					t.Fatalf("unexpected session new multi-word cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/session title Refatoração da API de Auth",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "title" || cmd.SessionTitle != "Refatoração da API de Auth" {
					t.Fatalf("unexpected session title cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/session rename "Sessão de Pesquisa"`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "title" || cmd.SessionTitle != "Sessão de Pesquisa" {
					t.Fatalf("unexpected session rename cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/session load sess-123",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdSession || cmd.SessionAction != "load" || cmd.SessionID != "sess-123" {
					t.Fatalf("unexpected session load cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/vista",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdVista || cmd.FilePath != "" || cmd.VistaToggle {
					t.Fatalf("unexpected /vista cmd: %+v", cmd)
				}
			},
		},
		{
			input: ":vista toggle",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdVista || !cmd.VistaToggle {
					t.Fatalf("unexpected :vista toggle cmd: %+v", cmd)
				}
			},
		},
		{
			input: `/vista "docs/plano v1.md"`,
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdVista || cmd.FilePath != "docs/plano v1.md" || cmd.VistaToggle {
					t.Fatalf("unexpected /vista file cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/q",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdQuit {
					t.Fatalf("unexpected quit cmd: %+v", cmd)
				}
			},
		},
		{
			input: "/quit",
			check: func(t *testing.T, cmd Command) {
				if cmd.Kind != CmdQuit {
					t.Fatalf("unexpected quit cmd: %+v", cmd)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			cmd, err := ParseCommand(tc.input)
			if err != nil {
				t.Fatalf("ParseCommand(%q) returned unexpected error: %v", tc.input, err)
			}
			tc.check(t, cmd)
		})
	}
}

func TestParseCommandErrors(t *testing.T) {
	badInputs := []string{
		"",
		"/",
		"/!",
		"/!   ",
		"/dispatch",
		"/session load",
		"/session title",
		"/session foo",
		"/reset extra",
		"/vista a b",
		"/agent a b c",
		`/dir "unterminated`,
		"/desconhecido",
	}

	for _, in := range badInputs {
		t.Run(in, func(t *testing.T) {
			if _, err := ParseCommand(in); err == nil {
				t.Fatalf("expected error for %q, got nil", in)
			}
		})
	}
}

func TestCompleteCommand(t *testing.T) {
	ctx := CompletionContext{
		Agents:        []string{"research", "agy-code"},
		AgentDescs:    map[string]string{"research": "pesquisa", "agy-code": "codigo"},
		MarkdownFiles: []string{"plano-auth.md", "spec api.md"},
		SessionIDs:    []string{"sess-01"},
		SessionTitles: map[string]string{"sess-01": "Implementar Auth"},
		Dirs:          []string{"~/marshell", "~/madcap"},
	}

	// Prefixo de comando.
	di := CompleteCommand("di", ctx)
	if len(di) < 2 || di[0].Insert != "dir" || di[1].Insert != "dispatch " {
		t.Fatalf("unexpected completions for 'di': %+v", di)
	}

	// Argumento de /agent.
	ag := CompleteCommand("agent r", ctx)
	if len(ag) != 1 || ag[0].Insert != "agent research" {
		t.Fatalf("unexpected completions for 'agent r': %+v", ag)
	}

	// Argumento de /view (com aspas quando há espaço no nome).
	vw := CompleteCommand("view spec", ctx)
	if len(vw) != 1 || vw[0].Insert != `view "spec api.md"` {
		t.Fatalf("unexpected completions for 'view spec': %+v", vw)
	}

	// Argumento de /session load (pode filtrar pelo título da sessão).
	sl := CompleteCommand("session load auth", ctx)
	if len(sl) != 1 || sl[0].Insert != "session load sess-01" {
		t.Fatalf("unexpected completions for 'session load auth': %+v", sl)
	}

	// Argumento de /vista (sugere toggle e arquivos .md).
	vs := CompleteCommand("vista tog", ctx)
	if len(vs) != 1 || vs[0].Insert != "vista toggle" {
		t.Fatalf("unexpected completions for 'vista tog': %+v", vs)
	}
}
