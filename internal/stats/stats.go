package stats

import (
	"fmt"
	"time"

	"ai-advent-challenge-10/internal/pricing"
)

// RequestStats содержит статистику одного запроса к API.
type RequestStats struct {
	Duration     time.Duration
	InputTokens  int64
	OutputTokens int64
	Cost         float64
	CostKnown    bool
}

// SessionStats аккумулирует статистику всей сессии.
type SessionStats struct {
	Requests        int
	TotalDuration   time.Duration
	TotalInput      int64
	TotalOutput     int64
	TotalCost       float64
	CostKnown       bool
	LastInputTokens int64 // inputTokens последнего запроса (≈ текущий размер контекста)
}

// NewRequestStats создаёт RequestStats с автоматическим расчётом стоимости.
func NewRequestStats(model string, duration time.Duration, inputTokens, outputTokens int64) *RequestStats {
	cost, known := pricing.CalculateCost(model, inputTokens, outputTokens)
	return &RequestStats{
		Duration:     duration,
		InputTokens:  inputTokens,
		OutputTokens: outputTokens,
		Cost:         cost,
		CostKnown:    known,
	}
}

// FormatRequest возвращает строку в формате:
// [ 1.23s | контекст: 150 | ответ: 420 | всего: 570 | $0.0082 ]
func (r *RequestStats) FormatRequest() string {
	total := r.InputTokens + r.OutputTokens
	if r.CostKnown {
		return fmt.Sprintf("[ %.2fs | контекст: %d | ответ: %d | всего: %d | $%.4f ]",
			r.Duration.Seconds(), r.InputTokens, r.OutputTokens, total, r.Cost)
	}
	return fmt.Sprintf("[ %.2fs | контекст: %d | ответ: %d | всего: %d | $? ]",
		r.Duration.Seconds(), r.InputTokens, r.OutputTokens, total)
}

// Add добавляет статистику запроса в сессионный аккумулятор.
func (s *SessionStats) Add(r *RequestStats) {
	s.Requests++
	s.TotalDuration += r.Duration
	s.TotalInput += r.InputTokens
	s.TotalOutput += r.OutputTokens
	s.LastInputTokens = r.InputTokens
	if r.CostKnown {
		s.TotalCost += r.Cost
		s.CostKnown = true
	}
}

// FormatSession возвращает итоговую строку статистики сессии.
func (s *SessionStats) FormatSession() string {
	if s.CostKnown {
		return fmt.Sprintf(
			"Сессия: %d запросов | %.2fs | контекст: %d | сгенерировано: %d | $%.4f",
			s.Requests, s.TotalDuration.Seconds(),
			s.LastInputTokens, s.TotalOutput, s.TotalCost,
		)
	}
	return fmt.Sprintf(
		"Сессия: %d запросов | %.2fs | контекст: %d | сгенерировано: %d | $?",
		s.Requests, s.TotalDuration.Seconds(),
		s.LastInputTokens, s.TotalOutput,
	)
}
