package strategy

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/history"
)

// SummaryStrategy оборачивает текущую логику суммаризации батчами.
// При compressionEnabled=false является no-op стратегией.
type SummaryStrategy struct {
	summaries          []string
	tailSize           int
	chunkSize          int
	compressionEnabled bool
	store              *history.Store // сохраняется при LoadState для persistSummary
}

// NewSummaryStrategy создаёт стратегию суммаризации.
func NewSummaryStrategy(compressionEnabled bool, tailSize, chunkSize int) *SummaryStrategy {
	return &SummaryStrategy{
		compressionEnabled: compressionEnabled,
		tailSize:           tailSize,
		chunkSize:          chunkSize,
	}
}

func (s *SummaryStrategy) Name() string { return "summary" }

// LoadState загружает summaries из БД — только если компрессия включена.
// Без этой проверки summaries из старых сессий попали бы в prompt при перезапуске
// с AGENT_COMPRESSION=false, что ломало бы обратную совместимость.
func (s *SummaryStrategy) LoadState(store *history.Store) error {
	s.store = store
	if store == nil || !s.compressionEnabled {
		return nil
	}
	sums, err := store.LoadSummaries()
	if err != nil {
		return err
	}
	s.summaries = make([]string, len(sums))
	for i, sm := range sums {
		s.summaries[i] = sm.Text
	}
	return nil
}

// LoadMessages загружает сообщения: если компрессия включена и есть summaries,
// загружает только сообщения после последнего summary; иначе — все.
func (s *SummaryStrategy) LoadMessages(store *history.Store) ([]anthropic.MessageParam, error) {
	if store == nil {
		return nil, nil
	}
	if s.compressionEnabled && len(s.summaries) > 0 {
		sums, err := store.LoadSummaries()
		if err != nil {
			return nil, err
		}
		if len(sums) > 0 {
			var maxEndID int64
			for _, sm := range sums {
				if sm.EndMsgID > maxEndID {
					maxEndID = sm.EndMsgID
				}
			}
			return store.LoadAfter(maxEndID)
		}
	}
	return store.LoadAll()
}

// PrepareMessages возвращает историю без изменений (обрезка в AfterResponse).
func (s *SummaryStrategy) PrepareMessages(h []anthropic.MessageParam) []anthropic.MessageParam {
	return h
}

// PrepareSystemExtra формирует блок <conversation_summary> из накопленных summaries.
func (s *SummaryStrategy) PrepareSystemExtra() string {
	if len(s.summaries) == 0 {
		return ""
	}
	block := strings.Join(s.summaries, "\n---\n")
	return "<conversation_summary>\n" + block + "\n</conversation_summary>"
}

// AfterResponse выполняет компрессию если нужно.
func (s *SummaryStrategy) AfterResponse(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, h []anthropic.MessageParam) []anthropic.MessageParam {
	if !s.compressionEnabled {
		return h
	}
	if len(h) <= s.tailSize+s.chunkSize {
		return h
	}

	archiveEnd := len(h) - s.tailSize
	for archiveEnd >= s.chunkSize {
		chunk := h[:s.chunkSize]

		summary, err := s.summarize(ctx, client, cfg, chunk)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка суммаризации, пропуск компрессии: %v\n", err)
			return h
		}

		s.persistSummary(summary, s.chunkSize)
		s.summaries = append(s.summaries, summary)

		h = h[s.chunkSize:]
		archiveEnd -= s.chunkSize
	}
	return h
}

// Clear сбрасывает summaries из памяти.
func (s *SummaryStrategy) Clear(store *history.Store) error {
	s.summaries = nil
	return nil
}

// StrategyInfo возвращает информацию о summaries для /context.
func (s *SummaryStrategy) StrategyInfo() StrategyDisplayInfo {
	compressedMsgs := 0
	if s.store != nil {
		if sums, err := s.store.LoadSummaries(); err == nil {
			for _, sm := range sums {
				compressedMsgs += sm.MsgCount
			}
		}
	}
	return StrategyDisplayInfo{
		Name:           "summary",
		SummaryCount:   len(s.summaries),
		CompressedMsgs: compressedMsgs,
	}
}

// GetSummaries возвращает тексты summaries (для /showsummary).
func (s *SummaryStrategy) GetSummaries() []string {
	return s.summaries
}

// summarize отправляет группу сообщений на суммаризацию.
func (s *SummaryStrategy) summarize(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, messages []anthropic.MessageParam) (string, error) {
	var sb strings.Builder
	for i, msg := range messages {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(string(msg.Role))
		sb.WriteString(": ")
		sb.WriteString(extractMsgText(msg))
	}

	model := cfg.Model
	if cfg.SummaryModel != "" {
		model = cfg.SummaryModel
	}

	reqCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	resp, err := client.Messages.New(reqCtx, anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 1024,
		System: []anthropic.TextBlockParam{
			{Text: "Кратко суммаризируй следующий фрагмент диалога. Сохрани ключевые факты, решения и контекст. Ответ дай одним абзацем на том же языке, на котором вёлся диалог."},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(sb.String())),
		},
	})
	if err != nil {
		return "", err
	}

	return extractResponseText(resp.Content), nil
}

// persistSummary сохраняет summary в SQLite.
func (s *SummaryStrategy) persistSummary(text string, count int) {
	if s.store == nil {
		return
	}

	sums, err := s.store.LoadSummaries()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось загрузить summaries для offset: %v\n", err)
		return
	}

	var compressedCount int
	for _, sm := range sums {
		compressedCount += sm.MsgCount
	}

	startID, err := s.store.MessageIDAt(compressedCount)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось получить start_msg_id: %v\n", err)
		return
	}

	endID, err := s.store.MessageIDAt(compressedCount + count - 1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось получить end_msg_id: %v\n", err)
		return
	}

	if err := s.store.SaveSummary(text, startID, endID, count); err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить summary: %v\n", err)
	}
}
