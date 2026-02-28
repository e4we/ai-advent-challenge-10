package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"

	"ai-advent-challenge-10/internal/config"
	"ai-advent-challenge-10/internal/history"
	"ai-advent-challenge-10/internal/stats"
)

// Agent инкапсулирует клиент Anthropic API, историю диалога и статистику сессии.
type Agent struct {
	client    anthropic.Client
	cfg       *config.Config
	history   []anthropic.MessageParam
	session   *stats.SessionStats
	store     *history.Store
	summaries []string // тексты summary в хронологическом порядке
}

// New создаёт нового агента с переданной конфигурацией.
// store может быть nil — тогда история не сохраняется на диск.
func New(cfg *config.Config, store *history.Store) *Agent {
	client := anthropic.NewClient(option.WithAPIKey(cfg.APIKey))
	return &Agent{
		client:  client,
		cfg:     cfg,
		history: make([]anthropic.MessageParam, 0),
		session: &stats.SessionStats{},
		store:   store,
	}
}

// LoadHistory загружает сохранённую историю из Store в память.
// При включённой компрессии загружает summaries и только сообщения после последнего summary.
func (a *Agent) LoadHistory() error {
	if a.store == nil {
		return nil
	}

	if a.cfg.CompressionEnabled {
		sums, err := a.store.LoadSummaries()
		if err != nil {
			return err
		}
		if len(sums) > 0 {
			a.summaries = make([]string, len(sums))
			var maxEndID int64
			for i, s := range sums {
				a.summaries[i] = s.Text
				if s.EndMsgID > maxEndID {
					maxEndID = s.EndMsgID
				}
			}
			messages, err := a.store.LoadAfter(maxEndID)
			if err != nil {
				return err
			}
			a.history = messages
			return nil
		}
	}

	messages, err := a.store.LoadAll()
	if err != nil {
		return err
	}
	a.history = messages
	return nil
}

// HistoryLen возвращает количество сообщений в истории.
func (a *Agent) HistoryLen() int {
	return len(a.history)
}

// Send отправляет текстовое сообщение без стриминга и возвращает текст ответа + статистику.
func (a *Agent) Send(ctx context.Context, input string) (string, *stats.RequestStats, error) {
	return a.sendMessage(ctx, anthropic.NewUserMessage(anthropic.NewTextBlock(input)))
}

// SendStreaming отправляет текстовое сообщение со стримингом, записывая текст в writer.
func (a *Agent) SendStreaming(ctx context.Context, input string, writer io.Writer) (*stats.RequestStats, error) {
	return a.sendMessageStreaming(ctx, anthropic.NewUserMessage(anthropic.NewTextBlock(input)), writer)
}

// SendMessage отправляет произвольный MessageParam без стриминга.
func (a *Agent) SendMessage(ctx context.Context, msg anthropic.MessageParam) (string, *stats.RequestStats, error) {
	return a.sendMessage(ctx, msg)
}

// SendMessageStreaming отправляет произвольный MessageParam со стримингом.
func (a *Agent) SendMessageStreaming(ctx context.Context, msg anthropic.MessageParam, writer io.Writer) (*stats.RequestStats, error) {
	return a.sendMessageStreaming(ctx, msg, writer)
}

// sendMessage — внутренняя логика отправки без стриминга.
func (a *Agent) sendMessage(ctx context.Context, userMsg anthropic.MessageParam) (string, *stats.RequestStats, error) {
	a.history = append(a.history, userMsg)

	reqCtx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	params := a.buildParams()
	start := time.Now()
	resp, err := a.client.Messages.New(reqCtx, params)
	elapsed := time.Since(start)

	if err != nil {
		// Откат: убираем только что добавленное пользовательское сообщение
		a.history = a.history[:len(a.history)-1]
		return "", nil, fmtError(err)
	}

	text := extractText(resp.Content)
	assistantMsg := anthropic.NewAssistantMessage(anthropic.NewTextBlock(text))
	a.history = append(a.history, assistantMsg)

	a.persistMessages(
		a.history[len(a.history)-2], // user
		assistantMsg,                // assistant
	)

	reqStats := stats.NewRequestStats(a.cfg.Model, elapsed, resp.Usage.InputTokens, resp.Usage.OutputTokens)
	a.session.Add(reqStats)

	a.compressIfNeeded(ctx)

	return text, reqStats, nil
}

// sendMessageStreaming — внутренняя логика отправки со стримингом.
func (a *Agent) sendMessageStreaming(ctx context.Context, userMsg anthropic.MessageParam, writer io.Writer) (*stats.RequestStats, error) {
	a.history = append(a.history, userMsg)

	reqCtx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	params := a.buildParams()
	start := time.Now()
	stream := a.client.Messages.NewStreaming(reqCtx, params)

	var inputTokens, outputTokens int64
	var sb strings.Builder

	for stream.Next() {
		event := stream.Current()
		switch e := event.AsAny().(type) {
		case anthropic.MessageStartEvent:
			inputTokens = e.Message.Usage.InputTokens
		case anthropic.ContentBlockDeltaEvent:
			switch d := e.Delta.AsAny().(type) {
			case anthropic.TextDelta:
				fmt.Fprint(writer, d.Text)
				sb.WriteString(d.Text)
			}
		case anthropic.MessageDeltaEvent:
			outputTokens = e.Usage.OutputTokens
		}
	}

	elapsed := time.Since(start)

	if err := stream.Err(); err != nil {
		a.history = a.history[:len(a.history)-1]
		return nil, fmtError(err)
	}

	assistantMsg := anthropic.NewAssistantMessage(anthropic.NewTextBlock(sb.String()))
	a.history = append(a.history, assistantMsg)

	a.persistMessages(
		a.history[len(a.history)-2], // user
		assistantMsg,                // assistant
	)

	reqStats := stats.NewRequestStats(a.cfg.Model, elapsed, inputTokens, outputTokens)
	a.session.Add(reqStats)

	a.compressIfNeeded(ctx)

	return reqStats, nil
}

// ClearHistory очищает историю диалога (в памяти и в БД).
func (a *Agent) ClearHistory() error {
	a.history = make([]anthropic.MessageParam, 0)
	a.summaries = nil
	if a.store != nil {
		return a.store.Clear()
	}
	return nil
}

// persistMessages сохраняет сообщения в Store. Ошибки логируются, но не прерывают работу.
func (a *Agent) persistMessages(msgs ...anthropic.MessageParam) {
	if a.store == nil {
		return
	}
	for _, msg := range msgs {
		if err := a.store.SaveMessage(msg); err != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить сообщение: %v\n", err)
		}
	}
}

// SessionStats возвращает накопленную статистику сессии.
func (a *Agent) SessionStats() *stats.SessionStats {
	return a.session
}

// buildParams собирает параметры запроса к API.
func (a *Agent) buildParams() anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(a.cfg.Model),
		MaxTokens: int64(a.cfg.MaxTokens),
		Messages:  a.history,
	}

	// Собираем system prompt: пользовательский промпт + summaries
	var systemParts []string
	if a.cfg.SystemPrompt != "" {
		systemParts = append(systemParts, a.cfg.SystemPrompt)
	}
	if len(a.summaries) > 0 {
		block := strings.Join(a.summaries, "\n---\n")
		systemParts = append(systemParts, "<conversation_summary>\n"+block+"\n</conversation_summary>")
	}
	if len(systemParts) > 0 {
		params.System = []anthropic.TextBlockParam{
			{Text: strings.Join(systemParts, "\n\n")},
		}
	}

	if a.cfg.Temperature != nil {
		params.Temperature = anthropic.Float(*a.cfg.Temperature)
	}
	return params
}

// compressIfNeeded проверяет необходимость компрессии и выполняет её.
// Вызывается синхронно после успешного API-ответа.
func (a *Agent) compressIfNeeded(ctx context.Context) {
	if !a.cfg.CompressionEnabled {
		return
	}
	if len(a.history) <= a.cfg.TailSize+a.cfg.ChunkSize {
		return
	}

	// Архивная зона: всё кроме последних TailSize сообщений
	archiveEnd := len(a.history) - a.cfg.TailSize

	// Суммаризируем полными chunk'ами
	for archiveEnd >= a.cfg.ChunkSize {
		chunk := a.history[:a.cfg.ChunkSize]

		summary, err := a.summarize(ctx, chunk)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка суммаризации, пропуск компрессии: %v\n", err)
			return
		}

		a.persistSummary(summary, a.cfg.ChunkSize)
		a.summaries = append(a.summaries, summary)

		// Удаляем chunk из in-memory истории (не из SQLite)
		a.history = a.history[a.cfg.ChunkSize:]
		archiveEnd -= a.cfg.ChunkSize
	}
}

// summarize отправляет группу сообщений на суммаризацию через API.
func (a *Agent) summarize(ctx context.Context, messages []anthropic.MessageParam) (string, error) {
	var sb strings.Builder
	for i, msg := range messages {
		role := string(msg.Role)
		text := extractTextFromParam(msg)
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(role)
		sb.WriteString(": ")
		sb.WriteString(text)
	}

	model := a.cfg.Model
	if a.cfg.SummaryModel != "" {
		model = a.cfg.SummaryModel
	}

	prompt := "Кратко суммаризируй следующий фрагмент диалога. Сохрани ключевые факты, решения и контекст. Ответ дай одним абзацем на том же языке, на котором вёлся диалог."

	reqCtx, cancel := context.WithTimeout(ctx, a.cfg.Timeout)
	defer cancel()

	resp, err := a.client.Messages.New(reqCtx, anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 1024,
		System: []anthropic.TextBlockParam{
			{Text: prompt},
		},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(sb.String())),
		},
	})
	if err != nil {
		return "", fmtError(err)
	}

	return extractText(resp.Content), nil
}

// persistSummary сохраняет summary в SQLite если store доступен.
// count — количество сообщений в chunk'е, которые были в начале a.history до удаления.
func (a *Agent) persistSummary(text string, count int) {
	if a.store == nil {
		return
	}

	// Пересчитаем offset: сумма msg_count из всех предыдущих summaries в БД
	var compressedCount int
	sums, err := a.store.LoadSummaries()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось загрузить summaries для offset: %v\n", err)
		return
	}
	for _, s := range sums {
		compressedCount += s.MsgCount
	}

	startID, err := a.store.MessageIDAt(compressedCount)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось получить start_msg_id: %v\n", err)
		return
	}

	endID, err := a.store.MessageIDAt(compressedCount + count - 1)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось получить end_msg_id: %v\n", err)
		return
	}

	if err := a.store.SaveSummary(text, startID, endID, count); err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить summary: %v\n", err)
	}
}

// Summaries возвращает тексты summaries для использования в ContextInfo.
func (a *Agent) Summaries() []string {
	return a.summaries
}

// extractText извлекает текст из блоков контента ответа.
func extractText(content []anthropic.ContentBlockUnion) string {
	var sb strings.Builder
	for _, block := range content {
		if block.Type == "text" {
			sb.WriteString(block.Text)
		}
	}
	return sb.String()
}

// fmtError возвращает понятное сообщение об ошибках API.
func fmtError(err error) error {
	msg := err.Error()
	if strings.Contains(msg, "401") {
		return fmt.Errorf("ошибка авторизации: неверный или отсутствующий ANTHROPIC_API_KEY")
	}
	if strings.Contains(msg, "429") {
		return fmt.Errorf("превышен лимит запросов (rate limit): подождите и повторите")
	}
	if strings.Contains(msg, "529") {
		return fmt.Errorf("сервис Anthropic перегружен: попробуйте позже")
	}
	return err
}
