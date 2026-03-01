package strategy

import (
	"context"
	"time"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/history"
)

// ContextStrategy — контракт для стратегий управления контекстом.
type ContextStrategy interface {
	// Name возвращает идентификатор стратегии для отображения.
	Name() string

	// LoadState восстанавливает состояние стратегии из БД при старте.
	LoadState(store *history.Store) error

	// LoadMessages загружает историю сообщений согласно стратегии.
	LoadMessages(store *history.Store) ([]anthropic.MessageParam, error)

	// PrepareMessages возвращает сообщения для отправки в API.
	// Получает полную in-memory историю, возвращает подмножество.
	PrepareMessages(history []anthropic.MessageParam) []anthropic.MessageParam

	// PrepareSystemExtra возвращает дополнительный текст для system prompt
	// (summaries, facts и т.п.). Пустая строка = ничего не добавлять.
	PrepareSystemExtra() string

	// AfterResponse вызывается после успешного ответа API.
	// Может модифицировать историю (сжатие, обрезка окна).
	// Возвращает новую историю.
	AfterResponse(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig,
		history []anthropic.MessageParam) []anthropic.MessageParam

	// Clear сбрасывает внутреннее состояние стратегии (при /clear).
	Clear(store *history.Store) error

	// StrategyInfo возвращает данные для /context визуализации.
	StrategyInfo() StrategyDisplayInfo
}

// AfterResponseConfig — параметры, нужные стратегиям в AfterResponse.
type AfterResponseConfig struct {
	Model        string
	SummaryModel string
	MaxTokens    int
	Timeout      time.Duration
}

// StrategyDisplayInfo — данные для отображения в /context.
type StrategyDisplayInfo struct {
	Name           string
	SummaryCount   int      // кол-во summaries (для summary стратегии)
	CompressedMsgs int      // кол-во сжатых сообщений
	FactCount      int      // кол-во фактов (для sticky_facts)
	BranchName     string   // текущая ветка (для branching)
	BranchCount    int      // кол-во веток
	ExtraLines     []string // произвольные строки для вывода
}

// extractMsgText извлекает текст из MessageParam для отображения/суммаризации.
func extractMsgText(msg anthropic.MessageParam) string {
	var result string
	for _, block := range msg.Content {
		if block.OfText != nil {
			result += block.OfText.Text
		}
		if block.OfDocument != nil {
			if block.OfDocument.Source.OfText != nil {
				result += block.OfDocument.Source.OfText.Data
			} else if block.OfDocument.Source.OfBase64 != nil {
				result += "[PDF-документ]"
			}
		}
	}
	return result
}

// extractResponseText извлекает текст из блоков контента API-ответа.
func extractResponseText(content []anthropic.ContentBlockUnion) string {
	var result string
	for _, block := range content {
		if block.Type == "text" {
			result += block.Text
		}
	}
	return result
}
