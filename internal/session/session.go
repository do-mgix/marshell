package session

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	SenderUser   = "user"
	SenderAgent  = "agent"
	SenderSystem = "system"
)

type Message struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Sender    string    `json:"sender"`
	Agent     string    `json:"agent"`
	Content   string    `json:"content"`
}

type SessionMeta struct {
	ID          string    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	ResearchDir string    `json:"research_dir"`
	WorkDir     string    `json:"work_dir"`
	ActiveAgent string    `json:"active_agent"`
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

// Manager gerencia a persistência de sessões em JSONL e o reset de arquivos de contexto locais.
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
	now := time.Now()
	id := fmt.Sprintf("%s-%s", now.Format("20060102-150405"), randomHex(3))
	s := &Session{
		Meta: SessionMeta{
			ID:          id,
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

// AppendMessage adiciona uma mensagem na sessão em memória e grava em JSONL.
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
	// Buffer de até 8 MB para suportar respostas longas de agentes em uma linha JSONL.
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
				s.Messages = append(s.Messages, *rec.Message)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("ler sessão %s: %w", id, err)
	}
	if s.Meta.ID == "" {
		s.Meta.ID = id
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

// ContextFilePath resolve o arquivo de contexto local efetivo de um agente nesta sessão.
func (m *Manager) ContextFilePath(s *Session, agentName, configuredPath string) string {
	if strings.TrimSpace(configuredPath) != "" {
		return configuredPath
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

// ResetContext limpa e arquiva localmente o arquivo de contexto do agente/sessão sem chamar nenhum LLM.
// Retorna o caminho do arquivo arquivado (se havia conteúdo anterior) e o caminho do arquivo limpo.
func (m *Manager) ResetContext(s *Session, agentName, configuredPath string) (archivedPath string, targetPath string, err error) {
	targetPath = m.ContextFilePath(s, agentName, configuredPath)
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return "", targetPath, fmt.Errorf("criar diretório de contexto: %w", err)
	}

	info, statErr := os.Stat(targetPath)
	if statErr == nil && !info.IsDir() && info.Size() > 0 {
		archiveDir := filepath.Join(filepath.Dir(targetPath), "archive")
		if err := os.MkdirAll(archiveDir, 0o755); err != nil {
			return "", targetPath, fmt.Errorf("criar diretório de arquivo: %w", err)
		}
		stamp := time.Now().Format("20060102-150405")
		archivedPath = filepath.Join(archiveDir, fmt.Sprintf("%s.%s.bak", filepath.Base(targetPath), stamp))
		data, err := os.ReadFile(targetPath)
		if err != nil {
			return "", targetPath, fmt.Errorf("ler contexto para arquivar: %w", err)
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
