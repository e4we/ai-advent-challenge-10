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

// Open открывает (или создаёт) БД по указанному пути, включает WAL и создаёт таблицу.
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

// Clear удаляет все сообщения и summaries из БД.
func (s *Store) Clear() error {
	if _, err := s.db.Exec("DELETE FROM messages"); err != nil {
		return fmt.Errorf("ошибка очистки истории в БД: %w", err)
	}
	if _, err := s.db.Exec("DELETE FROM summaries"); err != nil {
		return fmt.Errorf("ошибка очистки summaries в БД: %w", err)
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
	return messages, rows.Err()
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
