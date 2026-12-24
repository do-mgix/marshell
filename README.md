# marshell

TUI em Go para orquestração de subagentes LLM via CLI (`gemini`, `claude`, `agy`, etc.), navegação fuzzy de diretórios estilo Telescope e execução paginada de comandos de shell (`:!cmd`), pensada para rodar sob demanda dentro do seu terminal (Alacritty/i3wm) sem substituir o shell padrão.

## Conceito Central: Separação Dir X / Dir Y

O `marshell` separa explicitamente dois contextos de execução:

- **Dir X (`research_dir`) — Agente de Pesquisa (`role = "research"`):** focado em pesquisa, arquitetura, discussão e criação de especificações/planos em `.md`. Nunca altera código do projeto diretamente.
- **Dir Y (`work_dir`) — Agente Real / Execução (`role = "code"`):** subagentes de código (`claude`, `gemini`, `agy`, etc.) que rodam com `cmd.Dir = work_dir` no projeto alvo.
- **Troca segura de diretório:** nenhum agente altera `work_dir` silenciosamente. Quando um agente emite uma diretiva estruturada (`MARSHELL_SUGGEST_DIR: /caminho/alvo` ou `@marshell:workdir /caminho/alvo`), a TUI exibe o prompt explícito `Mudar work_dir para <path>? [y/n]` e só atualiza estado/histórico após confirmação com `y`.

---

## Instalação

Requer Go 1.22+.

```bash
git clone git@github.com:do-mgix/marshell.git
cd marshell

# Compilar e instalar em ~/.local/bin
mkdir -p ~/.local/bin
go build -o ~/.local/bin/marshell ./cmd/marshell
```

Para executar:

```bash
marshell
# ou especificando um diretório de trabalho (Dir Y) ou config customizado:
marshell -dir ~/projetos/meu-app
marshell -config ~/.config/marshell/config.toml
```

---

## Configuração (`~/.config/marshell/config.toml`)

Na primeira execução, o `marshell` cria `~/.config/marshell/config.toml` automaticamente a partir do modelo em [`config.example.toml`](config.example.toml).

### Campos de `[[agents]]`
- `name`: identificador usado em `:agent` e `:dispatch`.
- `role`: `"research"` (usa `research_dir` / Dir X) ou `"code"` (usa `work_dir` / Dir Y).
- `mode`:
  - `"stream"`: captura `stdout` + `stderr` em tempo real no viewport com renderização Markdown (`glamour`) e spinner discreto na statusline.
  - `"interactive"`: pausa a TUI e entrega o TTY limpo ao subagente via `tea.ExecProcess` (útil para CLIs que pedem confirmações interativas), retomando o `marshell` ao encerrar.
- `command`: binário executável (executado diretamente via `exec.Command`, sem shell injection).
- `args`: lista de argumentos com placeholders seguros:
  - `{{prompt}}` — prompt digitado ou payload do `:dispatch`
  - `{{dir}}` — diretório efetivo da execução (`research_dir` ou `work_dir`)
  - `{{research_dir}}` — caminho do Dir X
  - `{{work_dir}}` — caminho do Dir Y
  - `{{context_file}}` — caminho do arquivo/diretório de contexto local
  - `{{spec_file}}` — caminho do arquivo `.md` quando invocado via `:dispatch`
- `context_path`: arquivo ou diretório de contexto local limpo/arquivado pelo comando determinístico `:reset`.

### Exemplo prático (`gemini`, `claude` e `agy`)

```toml
research_dir = "~/pesquisa"
submit_key = "enter" # "enter" | "ctrl+s" | "ctrl+enter"
default_agent = "research"

favorite_dirs = [
  "~/pesquisa",
  "~/projetos/marshell",
  "~/projetos/api",
]

[[agents]]
name = "research"
role = "research"
mode = "stream"
description = "Pesquisa e planejamento em Markdown no Dir X"
command = "gemini"
args = ["-p", "{{prompt}}"]
context_path = "~/.local/share/marshell/contexts/research.md"

[[agents]]
name = "claude"
role = "code"
mode = "stream"
description = "Execução de código via Claude CLI (streaming no viewport)"
command = "claude"
args = ["-p", "{{prompt}}"]
context_path = "~/.local/share/marshell/contexts/claude.md"

[[agents]]
name = "claude-tty"
role = "code"
mode = "interactive"
description = "Claude CLI interativo com TTY dedicado"
command = "claude"
args = ["{{prompt}}"]
context_path = "~/.local/share/marshell/contexts/claude.md"

[[agents]]
name = "gemini"
role = "code"
mode = "stream"
description = "Execução de código via Gemini CLI no Dir Y"
command = "gemini"
args = ["-p", "{{prompt}}"]
context_path = "~/.local/share/marshell/contexts/gemini.md"

[[agents]]
name = "agy"
role = "code"
mode = "interactive"
description = "Antigravity CLI interativo no Dir Y"
command = "agy"
args = ["{{prompt}}"]
context_path = "~/.local/share/marshell/contexts/agy.md"
```

---

## Fluxo de Trabalho Completo

1. **Pesquisar e planejar no Dir X (`research`):**
   - Inicie o `marshell` (agente padrão `research`, rodando em `~/pesquisa`).
   - Pressione `i` para entrar em `INSERT`, escreva seu pedido e envie para gerar/refinar um plano ou especificação (ex: `~/pesquisa/plano-auth.md`).
   - Se quiser inspecionar um `.md` salvo no Dir X, rode `:view` (picker fuzzy) ou `:view plano-auth.md`.
2. **Selecionar o projeto alvo (Dir Y):**
   - Pressione `Ctrl+p` (ou `:dir`) para abrir o picker Telescope e trocar `work_dir` instantaneamente.
   - Se o agente de pesquisa sugerir `MARSHELL_SUGGEST_DIR: /caminho/do/projeto`, confirme com `y` ou recuse com `n`.
3. **Despachar o `.md` para um subagente no Dir Y:**
   - Rode `:dispatch claude plano-auth.md` (ou `:dispatch claude` para escolher o `.md` via picker fuzzy).
   - O `marshell` lê o `.md` do Dir X, executa o subagente com `cmd.Dir = work_dir` (Dir Y) e registra o despacho na sessão JSONL.
4. **Inspecionar resultado via shell paginado:**
   - Rode `:! git status` ou `:! go test ./...` para abrir a saída em **texto puro** paginada (`Página X/Y`). Pressione `Esc` para fechar e voltar exatamente à linha em que estava.
5. **Resetar contexto sem chamar LLM:**
   - Rode `:reset` para arquivar e limpar localmente o `context_path` do agente ativo (arquivo ou diretório), sem gastar tokens nem acionar qualquer LLM.

---

## Atalhos e Comandos Determinísticos

### Statusline
Exibida na barra inferior em qualquer modo:

```text
[MODO] | agente (role) | dir ativo | Página X/Y
```

### Modo `NORMAL` (estilo Vim)
| Tecla | Ação |
| --- | --- |
| `j` / `k` | Rola 1 linha para baixo / cima |
| `Ctrl+d` / `Ctrl+u` | Meia página para baixo / cima |
| `Ctrl+f` / `Ctrl+b` ou `PgDn` / `PgUp` | Página inteira para baixo / cima |
| `g` / `G` | Início / fim do buffer (retoma auto-scroll no streaming) |
| `/` e `n` / `N` | Busca no buffer e navegação entre ocorrências |
| `i` | Entra em `INSERT` (foco no campo de prompt; `Esc` volta) |
| `:` | Entra em `COMMAND` |
| `Ctrl+p` | Abre o picker fuzzy Telescope de diretórios (`:dir`) |
| `Ctrl+c` | Cancela o agente/`:!cmd` em execução (envia `SIGTERM` → `SIGKILL` ao process group) ou sai se ocioso |
| `Esc` | Fecha overlay ativo / volta do `:!cmd` ou `:view` para a conversa |

### Comandos `:`
- `:! <cmd>` — Executa `<cmd>` via `sh -c` no diretório ativo em overlay paginado de texto puro.
- `:dir [caminho]` — Troca `work_dir` (sem argumentos abre picker Telescope com favoritos, histórico recente e subdiretórios).
- `:agent [nome]` — Alterna o agente ativo (sem argumentos abre picker fuzzy).
- `:dispatch <agente> [arquivo.md]` — Despacha um `.md` do Dir X para um subagente rodando no Dir Y.
- `:view [arquivo.md]` — Abre um `.md` no pager com renderização Glamour.
- `:reset` — Arquiva e limpa localmente o `context_path` do agente ativo (sem chamar LLM).
- `:session new [nome]` — Cria e ativa uma nova sessão JSONL em `~/.local/share/marshell/sessions/`.
- `:session` / `:session list` — Abre picker fuzzy de sessões persistidas para recarregar no viewport.
- `:session load <id>` — Carrega diretamente uma sessão pelo ID.
- `:q` / `:quit` — Encerra o `marshell` limpando processos filhos ativos.

---

## Desenvolvimento e Testes

```bash
go vet ./...
go test -race ./...
go build ./...
```
