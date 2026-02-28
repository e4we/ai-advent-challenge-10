package pricing

import "strings"

type modelPrice struct {
	key           string
	inputPerMTok  float64 // цена за 1M входных токенов, USD
	outputPerMTok float64 // цена за 1M выходных токенов, USD
}

// prices — таблица цен моделей (актуальна на февраль 2026).
// Поиск ведётся по подстроке model ID (самый длинный матч).
var prices = []modelPrice{
	{"claude-opus-4", 5.00, 25.00},
	{"claude-sonnet-4", 3.00, 15.00},
	{"claude-haiku-4-5", 1.00, 5.00},
	{"claude-3-5-haiku", 0.80, 4.00},
}

// CalculateCost возвращает оценку стоимости запроса в USD.
// known=false если модель отсутствует в таблице цен.
func CalculateCost(modelID string, inputTokens, outputTokens int64) (cost float64, known bool) {
	bestLen := 0
	var best *modelPrice

	lower := strings.ToLower(modelID)
	for i := range prices {
		key := prices[i].key
		if strings.Contains(lower, key) && len(key) > bestLen {
			bestLen = len(key)
			best = &prices[i]
		}
	}

	if best == nil {
		return 0, false
	}

	cost = float64(inputTokens)/1_000_000.0*best.inputPerMTok +
		float64(outputTokens)/1_000_000.0*best.outputPerMTok
	return cost, true
}
