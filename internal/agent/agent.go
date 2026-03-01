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
	"ai-advent-challenge-10/internal/strategy"
)

// Agent инкапсулирует клиент Anthropic API, историю диалога и статистику сессии.
type Agent struct {
	client   anthropic.Client
	cfg      *config.Config
	history  []anthropic.MessageParam
	session  *stats.SessionStats
	store    *history.Store
	strategy strategy.ContextStrategy
}

// New создаёт нового агента с переданной конфигурацией и стратегией управления контекстом.
// store может быть nil — тогда история не сохраняется на диск.
func New(cfg *config.Config, store *history.Store, strat strategy.ContextStrategy) *Agent {
	client := anthropic.NewClient(option.WithAPIKey(cfg.APIKey))
	return &Agent{
		client:   client,
		cfg:      cfg,
		history:  make([]anthropic.MessageParam, 0),
		session:  &stats.SessionStats{},
		store:    store,
		strategy: strat,
	}
}

// LoadHistory загружает сохранённую историю из Store в память через стратегию.
func (a *Agent) LoadHistory() error {
	if a.store == nil {
		return nil
	}

	if err := a.strategy.LoadState(a.store); err != nil {
		return err
	}

	messages, err := a.strategy.LoadMessages(a.store)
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

	a.history = a.strategy.AfterResponse(ctx, a.client, strategy.AfterResponseConfig{
		Model:        a.cfg.Model,
		SummaryModel: a.cfg.SummaryModel,
		MaxTokens:    a.cfg.MaxTokens,
		Timeout:      a.cfg.Timeout,
	}, a.history)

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

	a.history = a.strategy.AfterResponse(ctx, a.client, strategy.AfterResponseConfig{
		Model:        a.cfg.Model,
		SummaryModel: a.cfg.SummaryModel,
		MaxTokens:    a.cfg.MaxTokens,
		Timeout:      a.cfg.Timeout,
	}, a.history)

	return reqStats, nil
}

// ClearHistory очищает историю диалога (в памяти и в БД), а также состояние стратегии.
func (a *Agent) ClearHistory() error {
	a.history = make([]anthropic.MessageParam, 0)
	if a.store != nil {
		if err := a.store.Clear(); err != nil {
			return err
		}
	}
	return a.strategy.Clear(a.store)
}

// persistMessages сохраняет сообщения в Store. Ошибки логируются, но не прерывают работу.
// При стратегии branching сохраняет в branch_messages если активна ветка.
func (a *Agent) persistMessages(msgs ...anthropic.MessageParam) {
	if a.store == nil {
		return
	}

	if b, ok := a.strategy.(*strategy.Branching); ok {
		if branchID, shouldBranch := b.ShouldPersistToBranch(); shouldBranch {
			for _, msg := range msgs {
				if err := a.store.SaveBranchMessage(branchID, msg); err != nil {
					fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить сообщение ветки: %v\n", err)
				}
			}
			return
		}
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

// Summaries возвращает тексты summaries (только для стратегии summary, иначе nil).
func (a *Agent) Summaries() []string {
	if ss, ok := a.strategy.(*strategy.SummaryStrategy); ok {
		return ss.GetSummaries()
	}
	return nil
}

// IsSummaryStrategy возвращает true если активна стратегия summary.
func (a *Agent) IsSummaryStrategy() bool {
	_, ok := a.strategy.(*strategy.SummaryStrategy)
	return ok
}

// --- Branching-методы ---

// Checkpoint создаёт checkpoint в текущей позиции истории.
func (a *Agent) Checkpoint(name string) error {
	b, ok := a.strategy.(*strategy.Branching)
	if !ok {
		return fmt.Errorf("стратегия branching не активна")
	}
	return b.DoCheckpoint(name, len(a.history), a.store)
}

// Branch создаёт новую ветку от последнего checkpoint.
func (a *Agent) Branch(name string) error {
	b, ok := a.strategy.(*strategy.Branching)
	if !ok {
		return fmt.Errorf("стратегия branching не активна")
	}
	return b.DoBranch(name, a.store)
}

// Branches возвращает список имён веток и текущую ветку.
func (a *Agent) Branches() ([]string, string) {
	b, ok := a.strategy.(*strategy.Branching)
	if !ok {
		return nil, ""
	}
	return b.GetBranches()
}

// Checkout переключается на указанную ветку, заменяет историю.
func (a *Agent) Checkout(name string) error {
	b, ok := a.strategy.(*strategy.Branching)
	if !ok {
		return fmt.Errorf("стратегия branching не активна")
	}
	msgs, err := b.DoCheckout(name, a.store)
	if err != nil {
		return err
	}
	a.history = msgs
	return nil
}

// buildParams собирает параметры запроса к API.
func (a *Agent) buildParams() anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(a.cfg.Model),
		MaxTokens: int64(a.cfg.MaxTokens),
		Messages:  a.strategy.PrepareMessages(a.history),
	}

	var systemParts []string
	if a.cfg.SystemPrompt != "" {
		systemParts = append(systemParts, a.cfg.SystemPrompt)
	}
	if extra := a.strategy.PrepareSystemExtra(); extra != "" {
		systemParts = append(systemParts, extra)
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
