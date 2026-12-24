package session

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	RoleUser   = "user"
	RoleAgent  = "agent"
	RoleSystem = "system"

	// Aliases mantidos por compatibilidade interna.
	SenderUser   = RoleUser
	SenderAgent  = RoleAgent
	SenderSystem = RoleSystem
)

type Message struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Role      string    `json:"role"`
	Sender    string    `json:"sender,omitempty"` // compatibilidade de leitura com JSONL legado
	Agent     string    `json:"agent"`
	Dir       string    `json:"dir,omitempty"`
	Content   string    `json:"content"`
}

func (m Message) EffectiveRole() string {
	if m.Role != "" {
		return m.Role
	}
	return m.Sender
}

type SessionMeta struct {
	ID          string    `json:"id"`
	Name        string    `json:"name,omitempty"`
	Title       string    `json:"title,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	ResearchDir string    `json:"research_dir"`
	WorkDir     string    `json:"work_dir"`
	ActiveAgent string    `json:"active_agent"`
	ActiveModel string    `json:"active_model,omitempty"`
}

// HasTitle indica se a sessão possui um título definido (gerado do prompt inicial ou nomeado).
func (m SessionMeta) HasTitle() bool {
	return strings.TrimSpace(m.Title) != "" || strings.TrimSpace(m.Name) != ""
}

// DisplayTitle retorna o título legível da sessão, com fallback para Name e ID.
func (m SessionMeta) DisplayTitle() string {
	if t := strings.TrimSpace(m.Title); t != "" {
		return t
	}
	if n := strings.TrimSpace(m.Name); n != "" {
		return n
	}
	return m.ID
}

type Session struct {
	Meta     SessionMeta
	Messages []Message
}

type jsonlRecord struct {
	Type    string       `json:"type"` // "meta" | "message"
	Meta    *SessionMeta `json:"meta,omitempty"`
	Message *Message     `json:"message,omitempty"`
}

// Manager gerencia a persistência de sessões em JSONL e o reset seguro de contextos locais.
type Manager struct {
	sessionsDir string
}

func NewManager(sessionsDir string) (*Manager, error) {
	if strings.TrimSpace(sessionsDir) == "" {
		return nil, errors.New("sessionsDir vazio")
	}
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		return nil, fmt.Errorf("criar diretório de sessões: %w", err)
	}
	return &Manager{sessionsDir: sessionsDir}, nil
}

func (m *Manager) SessionsDir() string {
	return m.sessionsDir
}

func (m *Manager) sessionPath(id string) string {
	return filepath.Join(m.sessionsDir, id+".jsonl")
}

// New cria e persiste uma nova sessão em JSONL.
func (m *Manager) New(researchDir, workDir, activeAgent string) (*Session, error) {
	return m.NewNamed("", researchDir, workDir, activeAgent)
}

var slugInvalidRe = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func sanitizeSessionName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	slug := slugInvalidRe.ReplaceAllString(strings.ToLower(name), "-")
	slug = strings.Trim(slug, "-_")
	if len(slug) > 32 {
		slug = slug[:32]
	}
	return slug
}

// NewNamed cria e persiste uma nova sessão com nome opcional em JSONL.
func (m *Manager) NewNamed(name, researchDir, workDir, activeAgent string) (*Session, error) {
	now := time.Now()
	stamp := now.Format("20060102-150405")
	slug := sanitizeSessionName(name)
	id := fmt.Sprintf("%s-%s", stamp, randomHex(3))
	if slug != "" {
		id = fmt.Sprintf("%s-%s-%s", slug, stamp, randomHex(2))
	}
	cleanName := strings.TrimSpace(name)
	s := &Session{
		Meta: SessionMeta{
			ID:          id,
			Name:        cleanName,
			Title:       NormalizeTitle(cleanName),
			CreatedAt:   now,
			UpdatedAt:   now,
			ResearchDir: researchDir,
			WorkDir:     workDir,
			ActiveAgent: activeAgent,
		},
		Messages: nil,
	}
	if err := m.appendRecord(s.Meta.ID, jsonlRecord{Type: "meta", Meta: &s.Meta}); err != nil {
		return nil, err
	}
	return s, nil
}

// SaveMeta registra uma atualização dos metadados da sessão (append-only).
func (m *Manager) SaveMeta(s *Session) error {
	if s == nil {
		return errors.New("sessão nula")
	}
	s.Meta.UpdatedAt = time.Now()
	return m.appendRecord(s.Meta.ID, jsonlRecord{Type: "meta", Meta: &s.Meta})
}

// SetTitle define manualmente o título da sessão e persiste os metadados atualizados.
func (m *Manager) SetTitle(s *Session, title string) error {
	if s == nil {
		return errors.New("sessão nula")
	}
	clean := NormalizeTitle(title)
	if clean == "" {
		return errors.New("título da sessão vazio")
	}
	s.Meta.Title = clean
	return m.SaveMeta(s)
}

// AppendMessage adiciona uma mensagem na sessão em memória e grava em JSONL.
// Se a sessão ainda não possuir título e a mensagem for o prompt inicial do usuário,
// gera automaticamente um resumo curto e o persiste nos metadados.
func (m *Manager) AppendMessage(s *Session, msg Message) error {
	if s == nil {
		return errors.New("sessão nula")
	}
	if msg.ID == "" {
		msg.ID = randomHex(4)
	}
	if msg.Timestamp.IsZero() {
		msg.Timestamp = time.Now()
	}
	if msg.Role == "" && msg.Sender != "" {
		msg.Role = msg.Sender
	}
	msg.Sender = "" // serializa de forma limpa com campo canônico "role"

	if msg.EffectiveRole() == RoleUser && strings.TrimSpace(s.Meta.Title) == "" {
		if n := NormalizeTitle(s.Meta.Name); n != "" {
			s.Meta.Title = n
		} else if summary := SummarizePrompt(msg.Content); summary != "" {
			s.Meta.Title = summary
		}
	}

	s.Messages = append(s.Messages, msg)
	s.Meta.UpdatedAt = msg.Timestamp
	if err := m.appendRecord(s.Meta.ID, jsonlRecord{Type: "message", Message: &msg}); err != nil {
		return err
	}
	return m.appendRecord(s.Meta.ID, jsonlRecord{Type: "meta", Meta: &s.Meta})
}

// Load carrega uma sessão pelo ID a partir do arquivo JSONL.
func (m *Manager) Load(id string) (*Session, error) {
	id = strings.TrimSpace(id)
	id = strings.TrimSuffix(id, ".jsonl")
	if id == "" || strings.Contains(id, string(os.PathSeparator)) {
		return nil, fmt.Errorf("id de sessão inválido: %q", id)
	}

	f, err := os.Open(m.sessionPath(id))
	if err != nil {
		return nil, fmt.Errorf("abrir sessão %s: %w", id, err)
	}
	defer f.Close()

	s := &Session{}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec jsonlRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return nil, fmt.Errorf("sessão %s linha %d inválida: %w", id, lineNo, err)
		}
		switch rec.Type {
		case "meta":
			if rec.Meta != nil {
				s.Meta = *rec.Meta
			}
		case "message":
			if rec.Message != nil {
				msg := *rec.Message
				if msg.Role == "" && msg.Sender != "" {
					msg.Role = msg.Sender
				}
				s.Messages = append(s.Messages, msg)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("ler sessão %s: %w", id, err)
	}
	if s.Meta.ID == "" {
		s.Meta.ID = id
	}
	// Compatibilidade com sessões JSONL antigas sem campo title:
	// deriva o título do Name ou do primeiro prompt do usuário.
	if strings.TrimSpace(s.Meta.Title) == "" {
		if n := NormalizeTitle(s.Meta.Name); n != "" {
			s.Meta.Title = n
		} else {
			for _, msg := range s.Messages {
				if msg.EffectiveRole() == RoleUser {
					if summary := SummarizePrompt(msg.Content); summary != "" {
						s.Meta.Title = summary
					}
					break
				}
			}
		}
	}
	return s, nil
}

// List retorna os metadados de todas as sessões persistidas ordenadas da mais recente para a mais antiga.
func (m *Manager) List() ([]SessionMeta, error) {
	entries, err := os.ReadDir(m.sessionsDir)
	if err != nil {
		return nil, fmt.Errorf("listar sessões: %w", err)
	}

	var list []SessionMeta
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		id := strings.TrimSuffix(entry.Name(), ".jsonl")
		s, err := m.Load(id)
		if err != nil {
			continue
		}
		list = append(list, s.Meta)
	}

	sort.Slice(list, func(i, j int) bool {
		return list[i].UpdatedAt.After(list[j].UpdatedAt)
	})
	return list, nil
}

// ContextFilePath resolve o caminho de contexto local efetivo de um agente nesta sessão.
func (m *Manager) ContextFilePath(s *Session, agentName, configuredPath string) string {
	if strings.TrimSpace(configuredPath) != "" {
		return filepath.Clean(configuredPath)
	}
	sid := "default"
	if s != nil && s.Meta.ID != "" {
		sid = s.Meta.ID
	}
	if agentName == "" {
		agentName = "agent"
	}
	return filepath.Join(m.sessionsDir, "contexts", fmt.Sprintf("%s-%s.md", sid, agentName))
}

func validateSafeResetTarget(targetPath string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if clean == "" || clean == "." || clean == ".." {
		return "", fmt.Errorf("caminho de contexto inseguro: %q", targetPath)
	}
	if !filepath.IsAbs(clean) {
		return "", fmt.Errorf("context_path deve ser absoluto: %q", targetPath)
	}
	if clean == string(os.PathSeparator) {
		return "", errors.New("recusado: context_path não pode apontar para a raiz /")
	}
	if home, err := os.UserHomeDir(); err == nil {
		cleanHome := filepath.Clean(home)
		if cleanHome == clean {
			return "", errors.New("recusado: context_path não pode apontar diretamente para o diretório HOME")
		}
		for _, protected := range []string{".gemini", ".config", ".local", ".marshell"} {
			if clean == filepath.Join(cleanHome, protected) {
				return "", fmt.Errorf("recusado: context_path não pode apagar pasta global %s", clean)
			}
		}
	}
	return clean, nil
}

// RotateSession arquiva o JSONL da sessão atual em sessions/archive/<id>.jsonl e cria
// uma nova sessão com novo ID preservando research_dir, work_dir, active_agent e name.
// Usado pelo :reset com agentes agy para reiniciar o contexto sem apagar pastas globais.
func (m *Manager) RotateSession(current *Session) (archivedPath string, fresh *Session, err error) {
	if current == nil {
		return "", nil, errors.New("sessão nula")
	}

	oldPath := m.sessionPath(current.Meta.ID)
	if info, statErr := os.Stat(oldPath); statErr == nil && !info.IsDir() {
		archiveDir := filepath.Join(m.sessionsDir, "archive")
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			return "", nil, fmt.Errorf("criar diretório de arquivo de sessões: %w", err)
		}
		archivedPath = filepath.Join(archiveDir, filepath.Base(oldPath))
		data, readErr := os.ReadFile(oldPath)
		if readErr != nil {
			return "", nil, fmt.Errorf("ler sessão para arquivar: %w", readErr)
		}
		if err := os.WriteFile(archivedPath, data, 0o644); err != nil {
			return "", nil, fmt.Errorf("gravar sessão arquivada: %w", err)
		}
		if err := os.Remove(oldPath); err != nil {
			return archivedPath, nil, fmt.Errorf("remover JSONL antigo após arquivar: %w", err)
		}
	}

	fresh, err = m.NewNamed(current.Meta.Name, current.Meta.ResearchDir, current.Meta.WorkDir, current.Meta.ActiveAgent)
	if err != nil {
		return archivedPath, nil, err
	}
	// Garante ID distinto mesmo se executado dentro do mesmo segundo.
	if fresh.Meta.ID == current.Meta.ID {
		oldFreshPath := m.sessionPath(fresh.Meta.ID)
		fresh.Meta.ID = fresh.Meta.ID + "-" + randomHex(2)
		_ = os.Remove(oldFreshPath)
		if err := m.appendRecord(fresh.Meta.ID, jsonlRecord{Type: "meta", Meta: &fresh.Meta}); err != nil {
			return archivedPath, nil, err
		}
	}
	return archivedPath, fresh, nil
}

// ResetContext limpa e arquiva localmente o arquivo ou diretório definido em context_path
// (ou o arquivo de contexto da sessão quando não configurado), sem chamar nenhum LLM
// e sem jamais modificar ou apagar caminhos fora do alvo configurado.
func (m *Manager) ResetContext(s *Session, agentName, configuredPath string) (archivedPath string, targetPath string, err error) {
	rawTarget := m.ContextFilePath(s, agentName, configuredPath)
	targetPath, err = validateSafeResetTarget(rawTarget)
	if err != nil {
		return "", rawTarget, err
	}

	info, statErr := os.Stat(targetPath)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return "", targetPath, fmt.Errorf("inspecionar contexto %s: %w", targetPath, statErr)
	}

	stamp := time.Now().Format("20060102-150405")

	// Caso 1: context_path é um diretório existente.
	if statErr == nil && info.IsDir() {
		entries, readErr := os.ReadDir(targetPath)
		if readErr != nil {
			return "", targetPath, fmt.Errorf("ler diretório de contexto %s: %w", targetPath, readErr)
		}
		if len(entries) > 0 {
			archiveDir := filepath.Join(filepath.Dir(targetPath), "archive", fmt.Sprintf("%s.%s", filepath.Base(targetPath), stamp))
			if err := copyDirContents(targetPath, archiveDir); err != nil {
				return "", targetPath, fmt.Errorf("arquivar diretório de contexto: %w", err)
			}
			archivedPath = archiveDir
			// Remove apenas os itens DENTRO de targetPath (nunca o diretório pai ou irmãos).
			for _, e := range entries {
				if err := os.RemoveAll(filepath.Join(targetPath, e.Name())); err != nil {
					return archivedPath, targetPath, fmt.Errorf("limpar item %s em contexto: %w", e.Name(), err)
				}
			}
		}
		return archivedPath, targetPath, nil
	}

	// Caso 2: context_path é um arquivo (existente ou novo).
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return "", targetPath, fmt.Errorf("criar diretório de contexto: %w", err)
	}

	if statErr == nil && info.Size() > 0 {
		archiveDir := filepath.Join(filepath.Dir(targetPath), "archive")
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			return "", targetPath, fmt.Errorf("criar diretório de arquivo: %w", err)
		}
		archivedPath = filepath.Join(archiveDir, fmt.Sprintf("%s.%s.bak", filepath.Base(targetPath), stamp))
		data, readErr := os.ReadFile(targetPath)
		if readErr != nil {
			return "", targetPath, fmt.Errorf("ler contexto para arquivar: %w", readErr)
		}
		if err := os.WriteFile(archivedPath, data, 0o644); err != nil {
			return "", targetPath, fmt.Errorf("gravar contexto arquivado: %w", err)
		}
	}

	if err := os.WriteFile(targetPath, []byte{}, 0o644); err != nil {
		return archivedPath, targetPath, fmt.Errorf("limpar contexto %s: %w", targetPath, err)
	}
	return archivedPath, targetPath, nil
}

func copyDirContents(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

func (m *Manager) appendRecord(id string, rec jsonlRecord) error {
	if err := os.MkdirAll(m.sessionsDir, 0o755); err != nil {
		return fmt.Errorf("garantir diretório de sessões: %w", err)
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("serializar registro JSONL: %w", err)
	}
	f, err := os.OpenFile(m.sessionPath(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("abrir JSONL da sessão: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("gravar JSONL da sessão: %w", err)
	}
	return nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
