package strategy

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"

	"ai-advent-challenge-10/internal/history"
)

// StickyFacts извлекает ключевые факты из диалога через LLM и сохраняет их.
// Факты передаются в system prompt при каждом запросе.
type StickyFacts struct {
	facts      map[string]string
	windowSize int
	factsModel string
	store      *history.Store
}

// NewStickyFacts создаёт стратегию sticky facts.
func NewStickyFacts(windowSize int, factsModel string) *StickyFacts {
	return &StickyFacts{
		facts:      make(map[string]string),
		windowSize: windowSize,
		factsModel: factsModel,
	}
}

func (s *StickyFacts) Name() string { return "sticky_facts" }

// LoadState загружает факты из БД.
func (s *StickyFacts) LoadState(store *history.Store) error {
	s.store = store
	if store == nil {
		return nil
	}
	facts, err := store.LoadFacts()
	if err != nil {
		return err
	}
	s.facts = facts
	return nil
}

// LoadMessages загружает последние windowSize сообщений из БД.
func (s *StickyFacts) LoadMessages(store *history.Store) ([]anthropic.MessageParam, error) {
	if store == nil {
		return nil, nil
	}
	return store.LoadLast(s.windowSize)
}

// PrepareMessages обрезает историю до последних windowSize сообщений.
func (s *StickyFacts) PrepareMessages(h []anthropic.MessageParam) []anthropic.MessageParam {
	if len(h) > s.windowSize {
		return h[len(h)-s.windowSize:]
	}
	return h
}

// PrepareSystemExtra формирует XML-блок с фактами.
func (s *StickyFacts) PrepareSystemExtra() string {
	if len(s.facts) == 0 {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("<known_facts>\n")

	// Сортируем ключи для детерминированного вывода
	keys := make([]string, 0, len(s.facts))
	for k := range s.facts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		v := s.facts[k]
		if v != "" {
			sb.WriteString(k)
			sb.WriteString(": ")
			sb.WriteString(v)
			sb.WriteString("\n")
		}
	}
	sb.WriteString("</known_facts>")
	return sb.String()
}

// AfterResponse вызывает LLM для обновления фактов и обрезает историю.
func (s *StickyFacts) AfterResponse(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, h []anthropic.MessageParam) []anthropic.MessageParam {
	// Обновляем факты из последнего обмена (user + assistant)
	if len(h) >= 2 {
		userMsg := h[len(h)-2]
		assistantMsg := h[len(h)-1]
		if err := s.updateFacts(ctx, client, cfg, userMsg, assistantMsg); err != nil {
			fmt.Fprintf(os.Stderr, "Предупреждение: ошибка обновления фактов: %v\n", err)
		}
	}

	// Обрезаем историю до windowSize
	if len(h) > s.windowSize {
		return h[len(h)-s.windowSize:]
	}
	return h
}

// Clear очищает факты из памяти и БД.
func (s *StickyFacts) Clear(store *history.Store) error {
	s.facts = make(map[string]string)
	if store != nil {
		return store.ClearFacts()
	}
	return nil
}

// StrategyInfo возвращает информацию о фактах.
func (s *StickyFacts) StrategyInfo() StrategyDisplayInfo {
	return StrategyDisplayInfo{
		Name:      "sticky_facts",
		FactCount: len(s.facts),
		ExtraLines: []string{
			fmt.Sprintf("Фактов: %d, окно: %d сообщений", len(s.facts), s.windowSize),
		},
	}
}

// updateFacts вызывает LLM для извлечения/обновления фактов из последнего обмена.
func (s *StickyFacts) updateFacts(ctx context.Context, client anthropic.Client, cfg AfterResponseConfig, userMsg, assistantMsg anthropic.MessageParam) error {
	// Форматируем текущие факты
	var existingFacts strings.Builder
	if len(s.facts) == 0 {
		existingFacts.WriteString("(нет)")
	} else {
		keys := make([]string, 0, len(s.facts))
		for k := range s.facts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s.facts[k] != "" {
				existingFacts.WriteString(k)
				existingFacts.WriteString(": ")
				existingFacts.WriteString(s.facts[k])
				existingFacts.WriteString("\n")
			}
		}
	}

	prompt := fmt.Sprintf(`Проанализируй последний обмен репликами в диалоге. Извлеки или обнови ключевые факты.

Текущие факты:
%s

Последнее сообщение пользователя:
%s

Ответ ассистента:
%s

Верни JSON-объект с обновлёнными фактами. Формат:
{"ключ": "значение", ...}

Правила:
- Сохраняй существующие факты, если они не опровергнуты
- Добавляй новые факты: цели, ограничения, предпочтения, решения, договорённости
- Удаляй факт, установив значение в пустую строку
- Ключи — короткие описательные названия на языке диалога
- Значения — краткие, конкретные`,
		existingFacts.String(),
		extractMsgText(userMsg),
		extractMsgText(assistantMsg),
	)

	model := cfg.Model
	if s.factsModel != "" {
		model = s.factsModel
	}

	reqCtx, cancel := context.WithTimeout(ctx, cfg.Timeout)
	defer cancel()

	resp, err := client.Messages.New(reqCtx, anthropic.MessageNewParams{
		Model:     anthropic.Model(model),
		MaxTokens: 1024,
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(prompt)),
		},
	})
	if err != nil {
		return err
	}

	responseText := extractResponseText(resp.Content)

	// Извлекаем JSON из ответа (LLM может обернуть его в markdown)
	jsonStr := extractJSON(responseText)
	if jsonStr == "" {
		return nil
	}

	var raw map[string]any
	if err := json.Unmarshal([]byte(jsonStr), &raw); err != nil {
		return fmt.Errorf("ошибка парсинга фактов: %w", err)
	}

	// Обновляем факты и сохраняем в БД
	for k, v := range raw {
		var str string
		switch val := v.(type) {
		case string:
			str = val
		case nil:
			str = ""
		default:
			str = fmt.Sprintf("%v", val)
		}

		if str == "" {
			delete(s.facts, k)
			if s.store != nil {
				_ = s.store.DeleteFact(k)
			}
		} else {
			s.facts[k] = str
			if s.store != nil {
				if err := s.store.SaveFact(k, str); err != nil {
					fmt.Fprintf(os.Stderr, "Предупреждение: не удалось сохранить факт: %v\n", err)
				}
			}
		}
	}

	return nil
}

// extractJSON пытается извлечь JSON-объект из текста (даже если он обёрнут в markdown).
func extractJSON(text string) string {
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start == -1 || end == -1 || end < start {
		return ""
	}
	return text[start : end+1]
}
