package strategy

import (
	"context"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/history"
)

// SlidingWindow хранит только последние N сообщений, остальное отбрасывает.
type SlidingWindow struct {
	windowSize int
}

// NewSlidingWindow создаёт стратегию скользящего окна.
func NewSlidingWindow(windowSize int) *SlidingWindow {
	return &SlidingWindow{windowSize: windowSize}
}

func (s *SlidingWindow) Name() string { return "sliding_window" }

// LoadState — нет состояния для загрузки, сообщения загружаются в LoadMessages.
func (s *SlidingWindow) LoadState(store *history.Store) error { return nil }

// LoadMessages загружает последние windowSize сообщений из БД.
func (s *SlidingWindow) LoadMessages(store *history.Store) ([]anthropic.MessageParam, error) {
	if store == nil {
		return nil, nil
	}
	return store.LoadLast(s.windowSize)
}

// PrepareMessages возвращает историю без изменений (обрезка в AfterResponse).
func (s *SlidingWindow) PrepareMessages(h []anthropic.MessageParam) []anthropic.MessageParam {
	return h
}

func (s *SlidingWindow) PrepareSystemExtra() string { return "" }

// AfterResponse обрезает историю до последних windowSize сообщений.
func (s *SlidingWindow) AfterResponse(_ context.Context, _ anthropic.Client, _ AfterResponseConfig, h []anthropic.MessageParam) []anthropic.MessageParam {
	if len(h) > s.windowSize {
		return h[len(h)-s.windowSize:]
	}
	return h
}

func (s *SlidingWindow) Clear(store *history.Store) error { return nil }

func (s *SlidingWindow) StrategyInfo() StrategyDisplayInfo {
	return StrategyDisplayInfo{
		Name:       "sliding_window",
		ExtraLines: []string{formatLine("Размер окна", s.windowSize)},
	}
}

func formatLine(label string, value int) string {
	return label + ": " + itoa(value)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := make([]byte, 0, 10)
	neg := n < 0
	if neg {
		n = -n
	}
	for n > 0 {
		buf = append([]byte{byte('0' + n%10)}, buf...)
		n /= 10
	}
	if neg {
		buf = append([]byte{'-'}, buf...)
	}
	return string(buf)
}
