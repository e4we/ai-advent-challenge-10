# Дизайн: Стратегии управления контекстом

## Контекст

Текущая архитектура Agent жёстко привязана к единственной стратегии — суммаризация батчами (`compressIfNeeded`). Нет интерфейса для подмены стратегии. Требуется реализовать 3 новых стратегии управления контекстом с переключателем между ними.

---

## 1. Интерфейс ContextStrategy

Новый пакет `internal/strategy/strategy.go`:

```go
package strategy

import (
    "context"

    "github.com/anthropics/anthropic-sdk-go"
    "ai-advent-challenge-10/internal/history"
)

// ContextStrategy — контракт для стратегий управления контекстом.
type ContextStrategy interface {
    // Name возвращает идентификатор стратегии для отображения.
    Name() string

    // LoadState восстанавливает состояние стратегии из БД при старте.
    LoadState(store *history.Store) error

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
    Name             string
    SummaryCount     int      // кол-во summaries (для summary стратегии)
    CompressedMsgs   int      // кол-во сжатых сообщений
    FactCount        int      // кол-во фактов (для sticky_facts)
    BranchName       string   // текущая ветка (для branching)
    BranchCount      int      // кол-во веток
    ExtraLines       []string // произвольные строки для вывода
}
```

### Точки интеграции в Agent

| Метод Agent | Что делегируется стратегии | Метод стратегии |
|---|---|---|
| `buildParams()` | Какие сообщения отправлять | `PrepareMessages()` |
| `buildParams()` | Что добавить в system prompt | `PrepareSystemExtra()` |
| `compressIfNeeded()` | Обработка после ответа | `AfterResponse()` |
| `LoadHistory()` | Загрузка состояния из БД | `LoadState()` |
| `ClearHistory()` | Очистка состояния | `Clear()` |
| `ContextInfo()` | Данные для визуализации | `StrategyInfo()` |

---

## 2. Реализации стратегий

### 2.1 Sliding Window (`internal/strategy/sliding_window.go`)

**Принцип:** хранить только последние N сообщений, остальное отбрасывать.

```go
type SlidingWindow struct {
    windowSize int // из AGENT_WINDOW_SIZE, default: 20
}
```

| Метод | Поведение |
|---|---|
| `PrepareMessages(h)` | `return h` (обрезка в AfterResponse) |
| `PrepareSystemExtra()` | `return ""` |
| `AfterResponse(...)` | Если `len(h) > windowSize` → `return h[len(h)-windowSize:]` |
| `LoadState(store)` | Загрузить последние windowSize сообщений из БД (`store.LoadLast(n)`) |
| `Clear(store)` | Ничего дополнительного |

**Новый метод Store:** `LoadLast(n int) ([]anthropic.MessageParam, error)` — загружает последние N сообщений.

### 2.2 Sticky Facts (`internal/strategy/sticky_facts.go`)

**Принцип:** извлекать ключевые факты из диалога через LLM, хранить в key-value блоке, отправлять facts + последние N сообщений.

```go
type StickyFacts struct {
    facts      map[string]string // key → value
    windowSize int               // размер окна сообщений
    factsModel string            // модель для извлечения (может совпадать с основной)
}
```

| Метод | Поведение |
|---|---|
| `PrepareMessages(h)` | Если `len(h) > windowSize` → `return h[len(h)-windowSize:]`, иначе `return h` |
| `PrepareSystemExtra()` | Форматирует facts в XML-блок (см. ниже) |
| `AfterResponse(...)` | Вызывает LLM для извлечения/обновления фактов из последнего обмена. Обрезает историю до windowSize |
| `LoadState(store)` | Загружает facts из таблицы `facts` + последние windowSize сообщений |
| `Clear(store)` | `store.ClearFacts()` + очистка `s.facts` |

**Формат facts в system prompt:**

```xml
<known_facts>
цель: написать CLI-агента на Go
язык: Go 1.25
ограничения: без внешних зависимостей кроме anthropic-sdk-go
решение: использовать SQLite для персистенции
</known_facts>
```

**Промпт для извлечения фактов:**

```
Проанализируй последний обмен репликами в диалоге. Извлеки или обнови ключевые факты.

Текущие факты:
{existing_facts}

Последнее сообщение пользователя:
{user_message}

Ответ ассистента:
{assistant_message}

Верни JSON-объект с обновлёнными фактами. Формат:
{"ключ": "значение", ...}

Правила:
- Сохраняй существующие факты, если они не опровергнуты
- Добавляй новые факты: цели, ограничения, предпочтения, решения, договорённости
- Удаляй факт, установив значение в пустую строку
- Ключи — короткие описательные названия на языке диалога
- Значения — краткие, конкретные
```

**Новая таблица `facts`:**

```sql
CREATE TABLE IF NOT EXISTS facts (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    key        TEXT NOT NULL UNIQUE,
    value      TEXT NOT NULL,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

**Новые методы Store:**

```go
func (s *Store) SaveFact(key, value string) error     // INSERT OR REPLACE
func (s *Store) DeleteFact(key string) error           // DELETE
func (s *Store) LoadFacts() (map[string]string, error) // SELECT all
func (s *Store) ClearFacts() error                     // DELETE all
func (s *Store) LoadLast(n int) ([]MessageParam, error) // последние N сообщений
```

### 2.3 Branching (`internal/strategy/branching.go`)

**Принцип:** сохранение checkpoint'ов, создание веток от checkpoint, независимое продолжение в каждой ветке, переключение.

```go
type Branching struct {
    branches      map[string]*Branch // name → branch
    currentBranch string             // имя текущей ветки
    store         *history.Store
}

type Branch struct {
    Name         string
    CheckpointID int                        // id сообщения-checkpoint в БД
    Messages     []anthropic.MessageParam   // сообщения после checkpoint
}
```

| Метод | Поведение |
|---|---|
| `PrepareMessages(h)` | `return h` (история уже содержит только текущую ветку) |
| `PrepareSystemExtra()` | `return ""` (или краткое указание текущей ветки) |
| `AfterResponse(...)` | `return h` (без модификации) |
| `LoadState(store)` | Загружает ветки и сообщения текущей ветки |
| `Clear(store)` | `store.ClearBranches()` + очистка in-memory |

**Slash-команды (обрабатываются в REPL, делегируются стратегии):**

| Команда | Действие |
|---|---|
| `/checkpoint [имя]` | Сохраняет текущую позицию как checkpoint. Имя опционально (генерируется автоматически: `cp-1`, `cp-2`...) |
| `/branch <имя>` | Создаёт новую ветку от последнего checkpoint и переключается на неё |
| `/branches` | Показывает список веток с пометкой текущей |
| `/checkout <имя>` | Переключается на ветку: меняет in-memory историю на сообщения ветки |

**Механизм:**

1. **Checkpoint** — запоминает `len(history)` как точку ветвления. Все сообщения до этой точки — общий prefix для всех веток от этого checkpoint.
2. **Branch** — fork: копирует prefix, начинает независимую историю.
3. **Checkout** — заменяет `a.history` на prefix + сообщения ветки.
4. **Первая ветка** (`main`) создаётся автоматически при первом /checkpoint.

**Новые таблицы:**

```sql
CREATE TABLE IF NOT EXISTS branches (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    name            TEXT NOT NULL UNIQUE,
    checkpoint_idx  INTEGER NOT NULL,  -- индекс в in-memory history (точка ветвления)
    created_at      DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS branch_messages (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    branch_id  INTEGER NOT NULL REFERENCES branches(id),
    role       TEXT NOT NULL,
    content    TEXT NOT NULL,
    message_json TEXT NOT NULL,
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
```

**Новые методы Store:**

```go
func (s *Store) CreateBranch(name string, checkpointIdx int) (int64, error)
func (s *Store) LoadBranches() ([]BranchRecord, error)
func (s *Store) SaveBranchMessage(branchID int64, msg anthropic.MessageParam) error
func (s *Store) LoadBranchMessages(branchID int64) ([]anthropic.MessageParam, error)
func (s *Store) ClearBranches() error
func (s *Store) DeleteBranch(name string) error
```

**Интеграция с Agent:**

При branching стратегии `persistMessages` в Agent должен сохранять в `branch_messages` вместо `messages`, если активна ветка (не main до checkpoint). Для этого стратегия Branching предоставляет метод:

```go
func (b *Branching) ShouldPersistToBranch() (branchID int64, ok bool)
```

Agent проверяет это перед вызовом `persistMessages`.

---

## 3. Рефакторинг Agent

### Изменения в Agent struct

```go
type Agent struct {
    client   anthropic.Client
    cfg      *config.Config
    history  []anthropic.MessageParam
    session  *stats.SessionStats
    store    *history.Store
    strategy strategy.ContextStrategy // NEW: заменяет summaries []string
}
```

Поле `summaries []string` удаляется — оно инкапсулировано внутри стратегии Summary (обёртка текущей компрессии).

### Изменения в методах

**`New(cfg, store)` → `New(cfg, store, strat)`:**

```go
func New(cfg *config.Config, store *history.Store, strat strategy.ContextStrategy) *Agent {
    // ...
    return &Agent{
        client:   client,
        cfg:      cfg,
        history:  make([]anthropic.MessageParam, 0),
        session:  &stats.SessionStats{},
        store:    store,
        strategy: strat,
    }
}
```

**`LoadHistory()`:**

```go
func (a *Agent) LoadHistory() error {
    if a.store == nil {
        return nil
    }
    // Стратегия загружает своё состояние
    if err := a.strategy.LoadState(a.store); err != nil {
        return err
    }
    // Загрузка сообщений зависит от стратегии
    // Для sliding_window: LoadLast(windowSize)
    // Для sticky_facts: LoadLast(windowSize)
    // Для branching: LoadAll() или LoadBranchMessages()
    // Для summary: LoadAfter(maxEndID) или LoadAll()
    // → Делегируем стратегии через LoadState, которая сама устанавливает историю
    messages, err := a.strategy.LoadMessages(a.store)
    a.history = messages
    return err
}
```

> **Примечание:** добавляем `LoadMessages(store) ([]MessageParam, error)` в интерфейс стратегии для загрузки истории.

**`buildParams()`:**

```go
func (a *Agent) buildParams() anthropic.MessageNewParams {
    params := anthropic.MessageNewParams{
        Model:     anthropic.Model(a.cfg.Model),
        MaxTokens: int64(a.cfg.MaxTokens),
        Messages:  a.strategy.PrepareMessages(a.history), // CHANGED
    }

    var systemParts []string
    if a.cfg.SystemPrompt != "" {
        systemParts = append(systemParts, a.cfg.SystemPrompt)
    }
    if extra := a.strategy.PrepareSystemExtra(); extra != "" { // CHANGED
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
```

**`compressIfNeeded()` → вызов `AfterResponse()`:**

```go
// В sendMessage/sendMessageStreaming, после persistMessages и stats:
a.history = a.strategy.AfterResponse(ctx, a.client, strategy.AfterResponseConfig{
    Model:        a.cfg.Model,
    SummaryModel: a.cfg.SummaryModel,
    MaxTokens:    a.cfg.MaxTokens,
    Timeout:      a.cfg.Timeout,
}, a.history)
```

**`ClearHistory()`:**

```go
func (a *Agent) ClearHistory() error {
    a.history = make([]anthropic.MessageParam, 0)
    if a.store != nil {
        if err := a.store.Clear(); err != nil {
            return err
        }
    }
    return a.strategy.Clear(a.store)
}
```

---

## 4. Обёртка текущей компрессии — SummaryStrategy

Файл: `internal/strategy/summary.go`

Оборачивает текущую логику `compressIfNeeded` + `summarize` из agent.go:

```go
type SummaryStrategy struct {
    summaries  []string
    tailSize   int
    chunkSize  int
}
```

| Метод | Поведение (перенос из agent.go) |
|---|---|
| `PrepareMessages(h)` | `return h` |
| `PrepareSystemExtra()` | Формирует `<conversation_summary>` блок из `s.summaries` |
| `AfterResponse(...)` | Логика текущего `compressIfNeeded` + `summarize` |
| `LoadState(store)` | `store.LoadSummaries()` → заполняет `s.summaries` |
| `LoadMessages(store)` | Если есть summaries → `store.LoadAfter(maxEndID)`, иначе `store.LoadAll()` |
| `Clear(store)` | `s.summaries = nil` |

Это обеспечивает **полную обратную совместимость**: при `AGENT_STRATEGY=summary` (или не задано) поведение идентично текущему.

---

## 5. Конфигурация

### Новые поля Config

```go
type Config struct {
    // ... существующие поля ...

    // Стратегия контекста
    Strategy   string // AGENT_STRATEGY: "summary" (default), "sliding_window", "sticky_facts", "branching"
    WindowSize int    // AGENT_WINDOW_SIZE: размер окна для sliding_window и sticky_facts, default: 20
    FactsModel string // AGENT_FACTS_MODEL: модель для извлечения фактов, default: "" (= основная)
}
```

### Env-переменные и CLI-флаги

| Параметр | Env | CLI | Default | Описание |
|---|---|---|---|---|
| Strategy | `AGENT_STRATEGY` | `-strategy` | `summary` | Стратегия управления контекстом |
| WindowSize | `AGENT_WINDOW_SIZE` | `-window-size` | `20` | Размер окна сообщений |
| FactsModel | `AGENT_FACTS_MODEL` | — | `""` | Модель для извлечения фактов |

### Валидация

```go
validStrategies := map[string]bool{
    "summary": true, "sliding_window": true, "sticky_facts": true, "branching": true,
}
if !validStrategies[cfg.Strategy] {
    return nil, fmt.Errorf("неизвестная стратегия AGENT_STRATEGY=%q: допустимые значения: summary, sliding_window, sticky_facts, branching", cfg.Strategy)
}
if cfg.WindowSize <= 0 {
    return nil, fmt.Errorf("AGENT_WINDOW_SIZE должен быть положительным числом")
}
```

---

## 6. REPL

### Новые slash-команды

Только для стратегии `branching`:

| Команда | Описание |
|---|---|
| `/checkpoint [имя]` | Создать checkpoint (точку ветвления) |
| `/branch <имя>` | Создать ветку от последнего checkpoint |
| `/branches` | Показать список веток |
| `/checkout <имя>` | Переключиться на ветку |

### Изменения в существующих командах

- `/context` — отображает `StrategyInfo()` вместо hardcoded summary данных
- `/showsummary` — работает только для стратегии `summary`, для остальных выводит предупреждение
- `/help` — обновить список команд (branching-команды показывать только при стратегии branching)

### Баннер

Добавить строку: `Стратегия: {название}` в `printBanner()`.

---

## 7. Store — новые таблицы и методы

### Создание таблиц при Open()

Добавить в `Open()` создание таблиц `facts`, `branches`, `branch_messages` (рядом с `messages` и `summaries`). Таблицы создаются всегда (IF NOT EXISTS), независимо от стратегии.

### Новые методы

```go
// Facts
func (s *Store) SaveFact(key, value string) error
func (s *Store) LoadFacts() (map[string]string, error)
func (s *Store) ClearFacts() error

// Branches
func (s *Store) CreateBranch(name string, checkpointIdx int) (int64, error)
func (s *Store) LoadBranches() ([]BranchRecord, error)
func (s *Store) SaveBranchMessage(branchID int64, msg anthropic.MessageParam) error
func (s *Store) LoadBranchMessages(branchID int64) ([]anthropic.MessageParam, error)
func (s *Store) ClearBranches() error

// Messages
func (s *Store) LoadLast(n int) ([]anthropic.MessageParam, error)
```

---

## 8. Структура файлов

### Новые файлы

```
internal/strategy/
    strategy.go         — интерфейс ContextStrategy + вспомогательные типы
    summary.go          — SummaryStrategy (обёртка текущей компрессии)
    sliding_window.go   — SlidingWindowStrategy
    sticky_facts.go     — StickyFactsStrategy
    branching.go        — BranchingStrategy
```

### Изменяемые файлы

| Файл | Изменения |
|---|---|
| `internal/config/config.go` | +3 поля (Strategy, WindowSize, FactsModel), парсинг env, валидация |
| `internal/agent/agent.go` | Замена `summaries` на `strategy`, рефакторинг buildParams/compressIfNeeded/LoadHistory/ClearHistory. Удаление summarize(), persistSummary(), Summaries() — переносятся в SummaryStrategy |
| `internal/agent/context.go` | ContextInfo() использует strategy.StrategyInfo() |
| `internal/history/history.go` | +3 таблицы, +8 методов |
| `internal/repl/repl.go` | Новые slash-команды, обновление баннера и /help, /context, /showsummary |
| `main.go` | +2 CLI-флага (-strategy, -window-size), создание стратегии и передача в Agent |

---

## 9. Порядок реализации

### Шаг 1: Store — новые таблицы и методы
- Добавить таблицы `facts`, `branches`, `branch_messages` в `Open()`
- Реализовать `LoadLast()`, методы для facts и branches
- Минимальный набор для компиляции стратегий

### Шаг 2: Интерфейс стратегии
- Создать `internal/strategy/strategy.go` с интерфейсом и типами

### Шаг 3: SummaryStrategy — обёртка текущей компрессии
- Перенести логику `compressIfNeeded`, `summarize`, `persistSummary` из agent.go
- Убедиться, что поведение идентично текущему

### Шаг 4: Рефакторинг Agent
- Заменить `summaries []string` на `strategy ContextStrategy`
- Рефакторинг `buildParams`, `LoadHistory`, `ClearHistory`
- Заменить `compressIfNeeded` на вызов `strategy.AfterResponse`

### Шаг 5: Config + main.go
- Добавить новые поля и парсинг
- Фабрика стратегий в `main.go` (switch по `cfg.Strategy`)
- Передача стратегии в `agent.New()`

### Шаг 6: SlidingWindowStrategy
- Реализовать самую простую стратегию
- Проверить: при `-strategy sliding_window -window-size 10` хранятся только 10 последних сообщений

### Шаг 7: StickyFactsStrategy
- Реализовать извлечение фактов через LLM
- Проверить: facts появляются в system prompt, обновляются после каждого обмена

### Шаг 8: BranchingStrategy + REPL-команды
- Реализовать механизм checkpoint/branch/checkout
- Добавить slash-команды в REPL
- Проверить: создание веток, переключение, независимые диалоги

### Шаг 9: Обновление REPL
- Обновить баннер, /help, /context, /showsummary
- Условное отображение branching-команд

---

## 10. Верификация

### Ручное тестирование

1. **Обратная совместимость:** запуск без `-strategy` → поведение идентично текущему (суммаризация)
2. **Sliding Window:** `./agent -strategy sliding_window -window-size 5` → отправить 10 сообщений → `/context` показывает 5 сообщений
3. **Sticky Facts:** `./agent -strategy sticky_facts` → сказать "меня зовут Алексей, я пишу на Go" → проверить что facts сохранились → отправить ещё 20 сообщений → спросить "как меня зовут?" → агент должен помнить
4. **Branching:** `./agent -strategy branching` → диалог → `/checkpoint` → `/branch test1` → продолжить диалог → `/checkout main` → проверить что история вернулась к checkpoint → `/checkout test1` → проверить что ветка сохранилась
5. **Персистенция:** перезапуск приложения → состояние каждой стратегии восстанавливается из SQLite
