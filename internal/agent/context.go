package agent

import (
	"strings"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/pricing"
)

// ContextInfo содержит разбивку использования контекстного окна.
type ContextInfo struct {
	Model         string
	ContextWindow int  // макс. размер контекстного окна (токены)
	WindowKnown   bool // известен ли размер окна

	// Точное значение из последнего API-ответа (0 если не было запросов).
	LastInputTokens int64

	// Эвристическая оценка компонентов (токены).
	SystemPromptEst int
	UserMessagesEst int
	AssistantMsgEst int
	SummaryEst      int
	UserMsgCount    int
	AssistantMsgCount int
	TotalEstimated  int // сумма всех компонентов

	// Масштабированные значения (пропорционально LastInputTokens если доступен).
	SystemPromptScaled int
	UserMessagesScaled int
	AssistantMsgScaled int
	SummaryScaled      int
	TotalScaled        int
	HasAccurateTotal   bool // true если есть LastInputTokens

	// Компрессия
	SummaryCount       int  // количество summaries
	CompressionActive  bool // компрессия включена и есть summaries
	CompressedMsgCount int  // кол-во сообщений, заменённых summaries
}

// ContextInfo собирает информацию об использовании контекстного окна.
func (a *Agent) ContextInfo() *ContextInfo {
	info := &ContextInfo{
		Model: a.cfg.Model,
	}

	window, known := pricing.ContextWindow(a.cfg.Model)
	info.ContextWindow = window
	info.WindowKnown = known

	info.LastInputTokens = a.session.LastInputTokens

	if a.cfg.SystemPrompt != "" {
		info.SystemPromptEst = estimateTokens(a.cfg.SystemPrompt)
	}

	// Учёт summaries
	if len(a.summaries) > 0 {
		info.CompressionActive = true
		info.SummaryCount = len(a.summaries)
		for _, s := range a.summaries {
			info.SummaryEst += estimateTokens(s)
		}
		// summaries вставляются в system prompt с обёрткой
		info.SummaryEst += estimateTokens("<conversation_summary>\n\n</conversation_summary>")
		info.SummaryEst += estimateTokens("---\n") * (len(a.summaries) - 1)
		// Считаем сжатые сообщения через store
		if a.store != nil {
			if sums, err := a.store.LoadSummaries(); err == nil {
				for _, s := range sums {
					info.CompressedMsgCount += s.MsgCount
				}
			}
		}
	}

	for _, msg := range a.history {
		text := extractTextFromParam(msg)
		est := estimateTokens(text)
		switch string(msg.Role) {
		case "user":
			info.UserMessagesEst += est
			info.UserMsgCount++
		case "assistant":
			info.AssistantMsgEst += est
			info.AssistantMsgCount++
		}
	}

	info.TotalEstimated = info.SystemPromptEst + info.UserMessagesEst + info.AssistantMsgEst + info.SummaryEst

	if info.LastInputTokens > 0 && info.TotalEstimated > 0 {
		info.HasAccurateTotal = true
		info.TotalScaled = int(info.LastInputTokens)
		ratio := float64(info.LastInputTokens) / float64(info.TotalEstimated)
		info.SystemPromptScaled = int(float64(info.SystemPromptEst) * ratio)
		info.UserMessagesScaled = int(float64(info.UserMessagesEst) * ratio)
		info.AssistantMsgScaled = int(float64(info.AssistantMsgEst) * ratio)
		info.SummaryScaled = int(float64(info.SummaryEst) * ratio)
	} else {
		info.TotalScaled = info.TotalEstimated
		info.SystemPromptScaled = info.SystemPromptEst
		info.UserMessagesScaled = info.UserMessagesEst
		info.AssistantMsgScaled = info.AssistantMsgEst
		info.SummaryScaled = info.SummaryEst
	}

	return info
}

// estimateTokens — эвристическая оценка количества токенов в тексте.
// 1 руна ≈ 1 токен — грубая оценка, но при масштабировании по API-данным
// важны пропорции между компонентами, а не абсолютные значения.
func estimateTokens(text string) int {
	return utf8.RuneCountInString(text)
}

// extractTextFromParam извлекает текст из MessageParam для оценки размера контекста.
func extractTextFromParam(msg anthropic.MessageParam) string {
	var sb strings.Builder
	for _, block := range msg.Content {
		if block.OfText != nil {
			sb.WriteString(block.OfText.Text)
		}
		if block.OfDocument != nil {
			if block.OfDocument.Source.OfText != nil {
				sb.WriteString(block.OfDocument.Source.OfText.Data)
			} else if block.OfDocument.Source.OfBase64 != nil {
				sb.WriteString("[PDF-документ]")
			}
		}
	}
	return sb.String()
}
