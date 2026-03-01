package history

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go"
	_ "modernc.org/sqlite"
)

// Store обеспечивает персистентное хранение истории диалога в SQLite.
type Store struct {
	db *sql.DB
}

// Open открывает (или создаёт) БД по указанному пути, включает WAL и создаёт таблицы.
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть БД: %w", err)
	}

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось включить WAL: %w", err)
	}

	const createMessages = `
		CREATE TABLE IF NOT EXISTS messages (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			role         TEXT NOT NULL,
			content      TEXT NOT NULL,
			message_json TEXT NOT NULL,
			created_at   DATETIME NOT NULL DEFAULT (datetime('now'))
		)`
	if _, err := db.Exec(createMessages); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось создать таблицу messages: %w", err)
	}

	const createSummaries = `
		CREATE TABLE IF NOT EXISTS summaries (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			summary_text TEXT NOT NULL,
			start_msg_id INTEGER NOT NULL,
			end_msg_id   INTEGER NOT NULL,
			msg_count    INTEGER NOT NULL,
			created_at   DATETIME NOT NULL DEFAULT (datetime('now'))
		)`
	if _, err := db.Exec(createSummaries); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось создать таблицу summaries: %w", err)
	}

	const createFacts = `
		CREATE TABLE IF NOT EXISTS facts (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			key        TEXT NOT NULL UNIQUE,
			value      TEXT NOT NULL,
			updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)`
	if _, err := db.Exec(createFacts); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось создать таблицу facts: %w", err)
	}

	const createBranches = `
		CREATE TABLE IF NOT EXISTS branches (
			id              INTEGER PRIMARY KEY AUTOINCREMENT,
			name            TEXT NOT NULL UNIQUE,
			checkpoint_idx  INTEGER NOT NULL,
			created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
		)`
	if _, err := db.Exec(createBranches); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось создать таблицу branches: %w", err)
	}

	const createBranchMessages = `
		CREATE TABLE IF NOT EXISTS branch_messages (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			branch_id    INTEGER NOT NULL REFERENCES branches(id),
			role         TEXT NOT NULL,
			content      TEXT NOT NULL,
			message_json TEXT NOT NULL,
			created_at   DATETIME DEFAULT CURRENT_TIMESTAMP
		)`
	if _, err := db.Exec(createBranchMessages); err != nil {
		db.Close()
		return nil, fmt.Errorf("не удалось создать таблицу branch_messages: %w", err)
	}

	return &Store{db: db}, nil
}

// Close закрывает соединение с БД.
func (s *Store) Close() error {
	return s.db.Close()
}

// SaveMessage сериализует MessageParam в JSON и сохраняет в БД.
func (s *Store) SaveMessage(msg anthropic.MessageParam) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("ошибка сериализации сообщения: %w", err)
	}

	role := string(msg.Role)
	content := extractContent(msg)

	_, err = s.db.Exec(
		"INSERT INTO messages (role, content, message_json) VALUES (?, ?, ?)",
		role, content, string(data),
	)
	if err != nil {
		return fmt.Errorf("ошибка записи в БД: %w", err)
	}
	return nil
}

// LoadAll загружает все сообщения из БД в порядке вставки.
func (s *Store) LoadAll() ([]anthropic.MessageParam, error) {
	rows, err := s.db.Query("SELECT message_json FROM messages ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения из БД: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

// LoadFirst загружает первые n сообщений из БД.
func (s *Store) LoadFirst(n int) ([]anthropic.MessageParam, error) {
	rows, err := s.db.Query("SELECT message_json FROM messages ORDER BY id ASC LIMIT ?", n)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения из БД: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

// LoadLast загружает последние n сообщений из БД в хронологическом порядке.
func (s *Store) LoadLast(n int) ([]anthropic.MessageParam, error) {
	rows, err := s.db.Query(
		"SELECT message_json FROM (SELECT id, message_json FROM messages ORDER BY id DESC LIMIT ?) ORDER BY id ASC",
		n,
	)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения из БД: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

// Clear удаляет все сообщения, summaries, facts и ветки из БД.
func (s *Store) Clear() error {
	tables := []string{"branch_messages", "branches", "facts", "summaries", "messages"}
	for _, t := range tables {
		if _, err := s.db.Exec("DELETE FROM " + t); err != nil {
			return fmt.Errorf("ошибка очистки таблицы %s в БД: %w", t, err)
		}
	}
	return nil
}

// Summary представляет сжатое резюме группы сообщений.
type Summary struct {
	ID         int64
	StartMsgID int64
	EndMsgID   int64
	Text       string
	MsgCount   int
}

// SaveSummary сохраняет summary в БД.
func (s *Store) SaveSummary(text string, startID, endID int64, count int) error {
	_, err := s.db.Exec(
		"INSERT INTO summaries (summary_text, start_msg_id, end_msg_id, msg_count) VALUES (?, ?, ?, ?)",
		text, startID, endID, count,
	)
	if err != nil {
		return fmt.Errorf("ошибка записи summary в БД: %w", err)
	}
	return nil
}

// LoadSummaries загружает все summaries в хронологическом порядке.
func (s *Store) LoadSummaries() ([]Summary, error) {
	rows, err := s.db.Query("SELECT id, summary_text, start_msg_id, end_msg_id, msg_count FROM summaries ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения summaries из БД: %w", err)
	}
	defer rows.Close()

	var summaries []Summary
	for rows.Next() {
		var sm Summary
		if err := rows.Scan(&sm.ID, &sm.Text, &sm.StartMsgID, &sm.EndMsgID, &sm.MsgCount); err != nil {
			return nil, fmt.Errorf("ошибка сканирования summary: %w", err)
		}
		summaries = append(summaries, sm)
	}
	return summaries, rows.Err()
}

// ClearSummaries удаляет все summaries из БД.
func (s *Store) ClearSummaries() error {
	if _, err := s.db.Exec("DELETE FROM summaries"); err != nil {
		return fmt.Errorf("ошибка очистки summaries в БД: %w", err)
	}
	return nil
}

// LoadAfter загружает сообщения с id > afterID в порядке вставки.
func (s *Store) LoadAfter(afterID int64) ([]anthropic.MessageParam, error) {
	rows, err := s.db.Query("SELECT message_json FROM messages WHERE id > ? ORDER BY id ASC", afterID)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения из БД: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

// MessageIDAt возвращает id сообщения по его порядковому номеру (0-based offset).
func (s *Store) MessageIDAt(offset int) (int64, error) {
	var id int64
	err := s.db.QueryRow("SELECT id FROM messages ORDER BY id ASC LIMIT 1 OFFSET ?", offset).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("ошибка получения id сообщения по offset %d: %w", offset, err)
	}
	return id, nil
}

// --- Facts ---

// SaveFact сохраняет факт (INSERT OR REPLACE).
func (s *Store) SaveFact(key, value string) error {
	_, err := s.db.Exec(
		"INSERT OR REPLACE INTO facts (key, value, updated_at) VALUES (?, ?, datetime('now'))",
		key, value,
	)
	if err != nil {
		return fmt.Errorf("ошибка сохранения факта: %w", err)
	}
	return nil
}

// DeleteFact удаляет факт по ключу.
func (s *Store) DeleteFact(key string) error {
	_, err := s.db.Exec("DELETE FROM facts WHERE key = ?", key)
	if err != nil {
		return fmt.Errorf("ошибка удаления факта: %w", err)
	}
	return nil
}

// LoadFacts загружает все факты в виде map[key]value.
func (s *Store) LoadFacts() (map[string]string, error) {
	rows, err := s.db.Query("SELECT key, value FROM facts")
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения фактов: %w", err)
	}
	defer rows.Close()

	facts := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("ошибка сканирования факта: %w", err)
		}
		facts[key] = value
	}
	return facts, rows.Err()
}

// ClearFacts удаляет все факты из БД.
func (s *Store) ClearFacts() error {
	if _, err := s.db.Exec("DELETE FROM facts"); err != nil {
		return fmt.Errorf("ошибка очистки фактов: %w", err)
	}
	return nil
}

// --- Branches ---

// BranchRecord представляет запись ветки в БД.
type BranchRecord struct {
	ID            int64
	Name          string
	CheckpointIdx int
}

// CreateBranch создаёт новую ветку с указанным checkpointIdx.
func (s *Store) CreateBranch(name string, checkpointIdx int) (int64, error) {
	res, err := s.db.Exec(
		"INSERT INTO branches (name, checkpoint_idx) VALUES (?, ?)",
		name, checkpointIdx,
	)
	if err != nil {
		return 0, fmt.Errorf("ошибка создания ветки: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("ошибка получения id ветки: %w", err)
	}
	return id, nil
}

// LoadBranches загружает все ветки из БД.
func (s *Store) LoadBranches() ([]BranchRecord, error) {
	rows, err := s.db.Query("SELECT id, name, checkpoint_idx FROM branches ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения веток: %w", err)
	}
	defer rows.Close()

	var branches []BranchRecord
	for rows.Next() {
		var b BranchRecord
		if err := rows.Scan(&b.ID, &b.Name, &b.CheckpointIdx); err != nil {
			return nil, fmt.Errorf("ошибка сканирования ветки: %w", err)
		}
		branches = append(branches, b)
	}
	return branches, rows.Err()
}

// SaveBranchMessage сохраняет сообщение в ветке.
func (s *Store) SaveBranchMessage(branchID int64, msg anthropic.MessageParam) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("ошибка сериализации сообщения ветки: %w", err)
	}

	role := string(msg.Role)
	content := extractContent(msg)

	_, err = s.db.Exec(
		"INSERT INTO branch_messages (branch_id, role, content, message_json) VALUES (?, ?, ?, ?)",
		branchID, role, content, string(data),
	)
	if err != nil {
		return fmt.Errorf("ошибка записи сообщения ветки: %w", err)
	}
	return nil
}

// LoadBranchMessages загружает сообщения указанной ветки.
func (s *Store) LoadBranchMessages(branchID int64) ([]anthropic.MessageParam, error) {
	rows, err := s.db.Query(
		"SELECT message_json FROM branch_messages WHERE branch_id = ? ORDER BY id ASC",
		branchID,
	)
	if err != nil {
		return nil, fmt.Errorf("ошибка чтения сообщений ветки: %w", err)
	}
	defer rows.Close()

	return scanMessages(rows)
}

// ClearBranches удаляет все ветки и их сообщения из БД.
func (s *Store) ClearBranches() error {
	if _, err := s.db.Exec("DELETE FROM branch_messages"); err != nil {
		return fmt.Errorf("ошибка очистки сообщений веток: %w", err)
	}
	if _, err := s.db.Exec("DELETE FROM branches"); err != nil {
		return fmt.Errorf("ошибка очистки веток: %w", err)
	}
	return nil
}

// DeleteBranch удаляет ветку и её сообщения по имени.
func (s *Store) DeleteBranch(name string) error {
	var branchID int64
	err := s.db.QueryRow("SELECT id FROM branches WHERE name = ?", name).Scan(&branchID)
	if err != nil {
		return fmt.Errorf("ветка %q не найдена: %w", name, err)
	}

	if _, err := s.db.Exec("DELETE FROM branch_messages WHERE branch_id = ?", branchID); err != nil {
		return fmt.Errorf("ошибка удаления сообщений ветки: %w", err)
	}
	if _, err := s.db.Exec("DELETE FROM branches WHERE id = ?", branchID); err != nil {
		return fmt.Errorf("ошибка удаления ветки: %w", err)
	}
	return nil
}

// --- helpers ---

func scanMessages(rows *sql.Rows) ([]anthropic.MessageParam, error) {
	var messages []anthropic.MessageParam
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, fmt.Errorf("ошибка сканирования строки: %w", err)
		}
		var msg anthropic.MessageParam
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			return nil, fmt.Errorf("ошибка десериализации сообщения: %w", err)
		}
		messages = append(messages, msg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ошибка итерации по строкам: %w", err)
	}
	return messages, nil
}

// extractContent извлекает текстовое содержимое из MessageParam для человекочитаемого поля.
func extractContent(msg anthropic.MessageParam) string {
	data, err := json.Marshal(msg.Content)
	if err != nil {
		return ""
	}

	var blocks []struct {
		Text string `json:"text"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &blocks); err != nil {
		return string(data)
	}

	var result string
	for _, b := range blocks {
		if b.Type == "text" {
			result += b.Text
		}
	}
	return result
}
