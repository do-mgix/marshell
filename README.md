# marshell

TUI em Go para orquestração de subagentes LLM via CLI (com foco em **`agy` / Antigravity CLI** e compatível com outros CLIs como `claude`), navegação fuzzy de diretórios estilo Telescope e execução paginada de comandos de shell (`:!cmd`), pensada para rodar sob demanda dentro do seu terminal (Alacritty/i3wm) sem substituir o shell padrão.

## Conceito Central: Separação Dir X / Dir Y

O `marshell` separa explicitamente dois contextos de execução:

- **Dir X (`research_dir`, padrão `~/.marshell/docs`) — Agente de Pesquisa (`role = "research"`):** focado em pesquisa web, síntese técnica, arquitetura e criação de especificações/planos em `.md` dentro de `~/.marshell/docs`, apontando para o caminho real (`work_dir`). Nunca altera código de projetos diretamente.
  - **Isolamento automático (`GEMINI.md`):** na inicialização, o `marshell` garante a existência de um `GEMINI.md` mínimo em `~/.marshell/docs` (sem sobrescrever caso você já tenha personalizado o arquivo) instruindo o `agy` a atuar exclusivamente como agente de pesquisa.
- **Dir Y (`work_dir`) — Agente Real / Execução (`role = "code"`):** subagentes de código (ex: `agy-code`) que rodam com `cmd.Dir = work_dir` no projeto alvo.
- **Troca segura de diretório:** nenhum agente altera `work_dir` silenciosamente. Quando um agente emite `MARSHELL_SUGGEST_DIR: /caminho/alvo` (ou `@marshell:workdir /caminho/alvo`), a TUI exibe o prompt explícito `Mudar work_dir para <path>? [y/n]` e só atualiza estado/histórico após confirmação com `y`.

---

## Instalação

Requer Go 1.22+ e o `agy` (Antigravity CLI) instalado no `$PATH`.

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
marshell -config ~/.marshell/config.toml
```

### Integração de `cd` real no terminal (Bash / Zsh / Fish)

No Linux, um processo filho não pode alterar diretamente o diretório do shell pai ao encerrar. Para que trocas feitas com `Ctrl+p` / `:dir` apliquem um `cd` real no terminal onde o `marshell` foi executado, adicione uma linha ao seu shell:

```bash
# ~/.bashrc
eval "$(marshell -shell-init bash)"

# ~/.zshrc
eval "$(marshell -shell-init zsh)"

# ~/.config/fish/config.fish
marshell -shell-init fish | source
```

Internamente, `Ctrl+p` / `:dir` também executa `os.Chdir` no processo do `marshell`, atualiza a statusline e faz `:! <cmd>` rodar diretamente no `work_dir` selecionado.

---

## Configuração (`~/.marshell/config.toml`)

Todos os arquivos internos do `marshell` ficam centralizados em `~/.marshell/` (ou `$MARSHELL_HOME`):
- `~/.marshell/config.toml` — configuração principal
- `~/.marshell/docs/` — arquivos `.md` de pesquisa e `GEMINI.md` do agente `research`
- `~/.marshell/sessions/` — sessões JSONL, `contexts/` e `archive/`
- `~/.marshell/dir_history.json` — histórico recente de diretórios

Na primeira execução, o `marshell` cria `~/.marshell/config.toml` automaticamente a partir do modelo em [`config.example.toml`](config.example.toml).

### Campos de `[[agents]]`
- `name`: identificador usado em `:agent` e `:dispatch`.
- `role`: `"research"` (usa `research_dir` / Dir X) ou `"code"` (usa `work_dir` / Dir Y).
- `mode`:
  - `"stream"`: captura `stdout` + `stderr` em tempo real no viewport com renderização Markdown (`glamour`) e spinner discreto na statusline.
  - `"interactive"`: pausa a TUI e entrega o TTY limpo ao subagente via `tea.ExecProcess` (útil para confirmações interativas no `agy`), retomando o `marshell` ao encerrar.
- `command`: binário executável (executado diretamente via `exec.Command`, sem shell injection).
- `model`: opcional — quando definido, o `marshell` injeta automaticamente `--model <model>` na chamada ao CLI (`agy`, `aichat`, etc.). Você também pode alternar agente + modelo em tempo real via `Ctrl+a` (que lista automaticamente `agy models` e `aichat --list-models`).
- `dangerously_skip_permissions` (alias `yolo`): opcional (padrão `false`) — pode ser definido **por agente** dentro de `[[agents]]` ou **globalmente** no topo do `config.toml` (aplicando a todos os agentes suportados como `agy`/`claude` — **use com cautela, pois aprova ferramentas sem confirmação**). Quando ativo, exibe `[YOLO]` na statusline e no picker `Ctrl+a`.
- `args`: lista de argumentos com placeholders seguros:
  - `{{prompt}}` — prompt digitado ou payload do `:dispatch`
  - `{{dir}}` — diretório efetivo da execução (`research_dir` ou `work_dir`)
  - `{{research_dir}}` — caminho do Dir X
  - `{{work_dir}}` — caminho do Dir Y
  - `{{context_file}}` — caminho do arquivo/diretório de contexto local (para agentes não-`agy`)
  - `{{spec_file}}` — caminho do arquivo `.md` quando invocado via `:dispatch`
  - `{{session_id}}` — ID da sessão atual do `marshell` (também exposto em `MARSHELL_SESSION_ID`)
  - `{{model}}` — valor do campo `model`, caso queira posicioná-lo manualmente em `args`

### Exemplo prático com `agy`

```toml
research_dir = "~/.marshell/docs"
submit_key = "enter" # "enter" | "ctrl+s" | "ctrl+enter"
default_agent = "agy-research"

# ATENÇÃO (RISCO): ativa --dangerously-skip-permissions (yolo) para TODOS os agentes suportados
# dangerously_skip_permissions = false
# yolo = false

[vista]
enabled = true
binary = "vista"
# Vazio por padrão: nenhuma flag é injetada pelo marshell, delegando 100% aos dotfiles/padrões do vista.
static_args = []
play_args = []

favorite_dirs = [
  "~/.marshell/docs",
  "~/marshell",
]

[[agents]]
name = "agy-research"
role = "research"
mode = "stream"
description = "Agente de pesquisa e planejamento em Markdown via agy (~/.marshell/docs)"
command = "agy"
# model = "gemini-4-neon-high" # opcional (veja: Ctrl+a ou agy models)
# dangerously_skip_permissions = false # ou yolo = false
args = ["-p", "{{prompt}}"]

[[agents]]
name = "agy-code"
role = "code"
mode = "interactive"
description = "Agente de código interativo via agy com TTY dedicado (Dir Y)"
command = "agy"
# model = "gemini-4-neon-high" # opcional (veja: Ctrl+a ou agy models)
# dangerously_skip_permissions = false # ou yolo = false
args = ["-i", "{{prompt}}"]

[[agents]]
name = "aichat-research"
role = "research"
mode = "stream"
description = "Agente de pesquisa leve via aichat (streaming com sessão por ID)"
command = "aichat"
# model = "gemini:gemini-3.5-flash" # veja: Ctrl+a ou aichat --list-models
args = ["-s", "{{session_id}}", "--save-session", "{{prompt}}"]

[[agents]]
name = "aichat-code"
role = "code"
mode = "stream"
description = "Agente de código via aichat (não recomendado — sem edição autônoma de arquivos)"
command = "aichat"
# model = "gemini:gemini-3.1-pro-preview"
args = ["-s", "{{session_id}}", "--save-session", "{{prompt}}"]
```

> **Nota sobre `--conversation` no `agy`:** o `agy` suporta `--conversation <id>` (`-r`) para retomar uma conversa já existente por UUID, mas retorna erro se o ID ainda não existir. Por isso o template padrão usa `-p "{{prompt}}"` (modo stream) e `-i "{{prompt}}"` (modo interativo), mantendo `{{session_id}}` disponível para wrappers ou scripts que gerenciem IDs de conversa.

---

## Fluxo de Trabalho Completo

1. **Pesquisar e planejar em `~/.marshell/docs` (`agy-research` / `aichat-research`):**
   - Pressione `Alt+w` para entrar no modo `AGENT`, pressione `i` (`INSERT - AGENT`) e envie seu prompt.
   - O agente `agy-research` roda em **segundo plano persistente** (`agy --input-format stream-json --output-format stream-json`), mantendo a mesma conversa/contexto ativa (indicada por `● agy-research` na sub-página) para múltiplos turnos enquanto você navega entre outras abas ou executa comandos shell — sendo encerrado apenas ao fechar sua aba (`Ctrl+w`), rodar `/reset` ou sair com `Ctrl+c` total.
   - Ao trocar entre `agy-*` e `aichat-*` no meio de uma conversa (`Ctrl+a` ou `/agent`), o `marshell` avisa que o novo teleport não herdará o contexto automaticamente e oferece duas opções: **OK** (abre novo teleport limpo) ou **SHARE CONTEXT** (compartilha o contexto da conversa atual com o novo teleport).
   - Use `/view` (picker fuzzy) ou `/view plano-auth.md` para ler o `.md` paginado em uma sub-página.
2. **Selecionar o projeto alvo (Dir Y):**
   - Pressione `Ctrl+p` (ou `:dir`) para abrir o picker Telescope e trocar `work_dir` instantaneamente.
   - Se o agente de pesquisa sugerir `MARSHELL_SUGGEST_DIR: /caminho/do/projeto`, confirme com `y` ou recuse com `n`.
3. **Despachar o `.md` para o `agy-code` no Dir Y:**
   - Rode `:dispatch agy-code plano-auth.md` (ou `:dispatch agy-code` para escolher o `.md` via picker fuzzy).
   - O `marshell` lê o `.md` do Dir X, entrega o TTY ao `agy` rodando com `cmd.Dir = work_dir` (Dir Y) e registra o despacho na sessão JSONL.
4. **Executar comandos shell ou servidores diretamente em `INSERT - CMD`:**
   - Pressione `i` no modo `[NORMAL - CMD]` para entrar em `[INSERT - CMD]` e digite comandos diretamente (`git status`, `go test ./...`, `cd ~/projeto`, `npm run dev`), usando `↑`/`↓` para navegar no histórico real do terminal.
   - Use `Alt+w` (em `NORMAL` ou `INSERT`) para alternar entre **`CMD`** (comandos shell) e **`AGENT`** (prompts para subagentes).
   - Cada comando abre uma sub-página persistente (`1/1 - [cmd]`) que salva **todo o output no buffer completo** e renderiza com **lazy loading** via **`vista`** (invocado sem flags automáticas para respeitar os dotfiles do `vista`): apenas o limite da Página 1 é renderizado (travando o terminal sem descer nem continuar renderizando páginas seguintes), e as demais páginas (`Página 1/N`) são carregadas sob demanda ao navegar com `←`/`→` ou `j`/`l` (`Space`/`Esc` conclui o `typewriter`; `/vista toggle` alterna para texto puro/`glamour`).
   - Navegue entre sub-páginas com `Alt+1`..`Alt+9`, abra uma tela vazia com `Ctrl+t` e feche a sub-página atual com `Ctrl+w`.
5. **Resetar contexto de forma segura (`:reset`):**
   - Com agentes `agy`, `:reset` **nunca apaga pastas globais como `~/.gemini` ou `~/.marshell`**: ele arquiva o JSONL atual em `~/.marshell/sessions/archive/` e rotaciona para um novo `session_id` limpo, sem chamar nenhum LLM.

---

## Atalhos e Comandos Determinísticos

### Statusline
Exibida na barra inferior em qualquer modo (incluindo o modo `CMD`/`AGENT`, a sub-página ativa `1/1 - [cmd]` e o título resumido da sessão quando houver espaço):

```text
[NORMAL - CMD] | 1/1 - [cmd] | agente (role) | dir real | título da sessão | Página X/Y
```

### Modo `NORMAL` (estilo Vim)
| Tecla | Ação |
| --- | --- |
| `←` / `→` ou `j` / `l` | Página anterior / próxima página (re-renderiza o `vista` + `typewriter` a cada página; também `PgUp`/`PgDn`/`Ctrl+b`) |
| `↑` / `↓` ou `k` | Rola 1 linha para cima / baixo |
| `Ctrl+d` / `Ctrl+u` | Meia página para baixo / cima |
| `g` / `G` | Início / fim do buffer (retoma auto-scroll no streaming/logs) |
| `Ctrl+f` e `n` / `N` | Busca no buffer e navegação entre ocorrências |
| `Alt+w` | Cicla entre modo `CMD` (`NORMAL/INSERT - CMD`) e `AGENT` (`NORMAL/INSERT - AGENT`) |
| `Alt+1`..`Alt+9` | Alterna entre sub-páginas abertas (`1/1 - [cmd]`) |
| `Ctrl+t` | Abre uma nova sub-página vazia |
| `Ctrl+w` | Fecha a sub-página atual (encerra o comando ou o agente de pesquisa em segundo plano dela) |
| `i` | Entra em `INSERT - CMD` ou `INSERT - AGENT` (`Esc` volta; `↑`/`↓` navega histórico do terminal em `CMD`) |
| `/` | Entra em `COMMAND` com autocompletion de comandos e argumentos (`Tab` completa, `↑`/`↓` navega) |
| `/?` | Abre a ajuda completa com todos os comandos de `/` |
| `Ctrl+p` | Abre o picker fuzzy Telescope de diretórios (`/dir`) |
| `Ctrl+a` | Abre o picker fuzzy de agentes e modelos (`/agent`, listando `agy models` e `aichat --list-models`) |
| `Ctrl+s` | Abre o picker fuzzy de sessões persistidas (`/session list`) |
| `Ctrl+c` | Cancela o comando/agente ativo (`SIGTERM` → `SIGKILL` no process group) ou sai se ocioso |
| `Esc` | Sai do modo atual / fecha picker fuzzy (sem fechar a sub-página ativa) |

### Comandos `/` (TUI com autocompletion)
- `/?` / `/help` / `/h` — Abre a ajuda completa com todos os comandos possíveis de `/`.
- `/dir [caminho]` — Troca `work_dir` (sem argumentos abre picker Telescope com favoritos, histórico recente e subdiretórios).
- `/agent [nome] [modelo]` — Alterna o agente/modelo ativo (sem argumentos ou via `Ctrl+a` abre picker fuzzy com todos os modelos de `agy` e `aichat`).
- `/dispatch <agente> [arquivo.md]` — Despacha um `.md` de `~/.marshell/docs` para um subagente rodando no `work_dir`.
- `/view [arquivo.md]` (ou `/open`) — Abre um `.md` em uma sub-página (renderizado com `vista --static` quando habilitado, com fallback automático para Glamour).
- `/vista [caminho/arquivo]` — Abre o arquivo (ou, sem argumentos, o output da aba shell ativa, do `.md` aberto, da última resposta do agente ou picker dos `.md`) no player animado `vista --play --anim typewriter` via `tea.ExecProcess` (sai com `Ctrl+C`).
- `/vista toggle` — Alterna em tempo real entre `vista --static` e `glamour`/texto puro em todas as saídas do viewport da sessão atual.
- `/reset` — Rotaciona o `session_id` e arquiva o JSONL anterior (no `agy`) ou limpa/arquiva `context_path` (em outros agentes), sem chamar LLM.
- `/session` / `/session list` — Abre picker fuzzy de sessões persistidas exibindo o título resumido (atalho `Ctrl+s`).
- `/session new [nome]` — Cria e ativa uma nova sessão JSONL em `~/.marshell/sessions/`. Quando criada sem nome, o título é gerado automaticamente como um resumo do prompt inicial.
- `/session load <id>` — Carrega diretamente uma sessão pelo ID.
- `/session title <título>` (ou `/session rename <título>`) — Define ou altera manualmente o título da sessão ativa.
- `/! <cmd>` — Atalho alternativo para executar `<cmd>` no `work_dir` atual (além da execução direta em `INSERT - CMD`), compartilhando o mesmo histórico do terminal (`$HISTFILE` / `~/.bash_history` / `~/.zsh_history` / `fish_history`).
- `/quit` / `/q` / `/q!` — Encerra o `marshell` limpando processos filhos ativos.

---

## Desenvolvimento e Testes

```bash
go vet ./...
go test -race ./...
go build ./...
```
