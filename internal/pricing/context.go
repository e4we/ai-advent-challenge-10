package pricing

import "strings"

type modelContext struct {
	key           string
	contextWindow int // максимум токенов контекстного окна
}

// contexts — таблица размеров контекстных окон моделей.
// Поиск ведётся по подстроке model ID (самый длинный матч).
var contexts = []modelContext{
	{"claude-opus-4", 200_000},
	{"claude-sonnet-4", 200_000},
	{"claude-haiku-4-5", 200_000},
	{"claude-3-5-haiku", 200_000},
}

// ContextWindow возвращает размер контекстного окна модели в токенах.
// known=false если модель отсутствует в таблице.
func ContextWindow(modelID string) (window int, known bool) {
	bestLen := 0
	var best *modelContext

	lower := strings.ToLower(modelID)
	for i := range contexts {
		key := contexts[i].key
		if strings.Contains(lower, key) && len(key) > bestLen {
			bestLen = len(key)
			best = &contexts[i]
		}
	}

	if best == nil {
		return 0, false
	}
	return best.contextWindow, true
}
