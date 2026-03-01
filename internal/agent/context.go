package agent

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/pricing"
	"ai-advent-challenge-10/internal/strategy"
)

// ContextInfo содержит разбивку использования контекстного окна.
type ContextInfo struct {
	Model         string
	ContextWindow int  // макс. размер контекстного окна (токены)
	WindowKnown   bool // известен ли размер окна

	// Точное значение из последнего API-ответа (0 если не было запросов).
	LastInputTokens int64

	// Эвристическая оценка компонентов (токены).
	SystemPromptEst   int
	UserMessagesEst   int
	AssistantMsgEst   int
	SummaryEst        int
	UserMsgCount      int
	AssistantMsgCount int
	TotalEstimated    int

	// Масштабированные значения (пропорционально LastInputTokens если доступен).
	SystemPromptScaled int
	UserMessagesScaled int
	AssistantMsgScaled int
	SummaryScaled      int
	TotalScaled        int
	HasAccurateTotal   bool

	// Данные стратегии
	StrategyInfo       strategy.StrategyDisplayInfo
	CompressionActive  bool
	SummaryCount       int
	CompressedMsgCount int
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

	// Данные стратегии
	si := a.strategy.StrategyInfo()
	info.StrategyInfo = si
	if si.SummaryCount > 0 {
		info.CompressionActive = true
		info.SummaryCount = si.SummaryCount
		info.CompressedMsgCount = si.CompressedMsgs
	}

	// Оцениваем компоненты раздельно (как в оригинале):
	// SystemPromptEst — только cfg.SystemPrompt, SummaryEst — только extra от стратегии.
	// Это обеспечивает корректную разбивку в /context без двойного учёта.
	if a.cfg.SystemPrompt != "" {
		info.SystemPromptEst = estimateTokens(a.cfg.SystemPrompt)
	}
	if extra := a.strategy.PrepareSystemExtra(); extra != "" {
		info.SummaryEst = estimateTokens(extra)
	}

	// Используем сообщения, которые реально отправляются в API
	messages := a.strategy.PrepareMessages(a.history)
	for _, msg := range messages {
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

	info.TotalEstimated = info.SystemPromptEst + info.SummaryEst + info.UserMessagesEst + info.AssistantMsgEst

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

// StrategyName возвращает имя активной стратегии.
func (a *Agent) StrategyName() string {
	return a.strategy.Name()
}

// StrategyExtraLines возвращает дополнительные строки от стратегии для /context.
func (a *Agent) StrategyExtraLines() []string {
	return a.strategy.StrategyInfo().ExtraLines
}

// estimateTokens — эвристическая оценка количества токенов в тексте.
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

// formatStrategyInfo форматирует информацию о стратегии для отображения.
func formatStrategyInfo(si strategy.StrategyDisplayInfo) string {
	switch si.Name {
	case "branching":
		if si.BranchName != "" {
			return fmt.Sprintf("branching (ветка: %s, всего: %d)", si.BranchName, si.BranchCount)
		}
		return "branching"
	case "sticky_facts":
		return fmt.Sprintf("sticky_facts (фактов: %d)", si.FactCount)
	case "sliding_window":
		return "sliding_window"
	case "summary":
		if si.SummaryCount > 0 {
			return fmt.Sprintf("summary (summaries: %d, сжато: %d)", si.SummaryCount, si.CompressedMsgs)
		}
		return "summary"
	default:
		return si.Name
	}
}

// FormatStrategyInfo — публичная версия для repl.
func FormatStrategyInfo(si strategy.StrategyDisplayInfo) string {
	return formatStrategyInfo(si)
}
