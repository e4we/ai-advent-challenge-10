# Исследование проекта: Claude CLI Agent

## 1. Обзор

Go CLI-приложение — интерактивный REPL-чат с Claude API (Anthropic). Поддерживает стриминг ответов, персистентную историю в SQLite (WAL), автоматическое сжатие контекста через суммаризацию, загрузку файлов (текст/PDF), отслеживание стоимости.

- **Модуль:** `ai-advent-challenge-10`
- **Go:** 1.25.0
- **Зависимости:** `anthropic-sdk-go` v1.26.0, `modernc.org/sqlite` v1.46.1

---

## 2. Структура проекта

```
main.go                         — точка входа, CLI-флаги, запуск REPL
internal/
  config/
    config.go                   — Config struct, Load(), приоритет: CLI > env > .env > defaults
    dotenv.go                   — парсер .env (не перезаписывает установленные env vars)
  agent/
    agent.go                    — Agent struct, Send/SendStreaming, compression, buildParams
    context.go                  — ContextInfo, эвристика токенов, визуализация контекстного окна
  repl/
    repl.go                     — REPL-цикл, slash-команды, signal handling, ASCII-визуализация
    file.go                     — buildFileMessage: текст (UTF-8) и PDF (base64), лимит 10 МБ
  history/
    history.go                  — Store (SQLite), таблицы messages + summaries, WAL mode
  stats/
    stats.go                    — RequestStats, SessionStats, форматирование
  pricing/
    pricing.go                  — расчёт стоимости по таблице цен (longest substring match)
    context.go                  — размеры контекстных окон моделей
```

---

## 3. Архитектура и поток данных

### Инициализация

```
main.go → config.Load() → repl.Run(cfg)
  → history.Open(dbPath)        — SQLite + WAL + CREATE TABLE
  → agent.New(cfg, store)       — создание Agent с клиентом API
  → agent.LoadHistory()         — восстановление из БД (summaries + tail messages)
  → printBanner()               — вывод конфигурации
  → signal.Notify(SIGINT/SIGTERM) — graceful shutdown
  → REPL loop
```

### Обработка сообщения

```
User Input → REPL
  ├─ Slash-команда (/help, /clear, /stats, /context, /file, /showsummary, /exit)
  └─ Текст → Agent.SendStreaming() или Agent.Send()
       1. history.append(userMsg)
       2. buildParams() → system prompt (user + summaries) + history + model config
       3. API call с context.WithTimeout(cfg.Timeout)
       4. Парсинг ответа (streaming: event iterator / non-streaming: extractText)
       5. history.append(assistantMsg)
       6. persistMessages() → SQLite (warning при ошибке, не прерывает)
       7. stats.NewRequestStats() → pricing.CalculateCost()
       8. session.Add(reqStats)
       9. compressIfNeeded() → суммаризация старых сообщений
```

### Откат при ошибке API

При ошибке API (timeout, 401, 429, 529) user message удаляется из in-memory history (`a.history = a.history[:len(a.history)-1]`). Сообщение НЕ персистится в SQLite — откат чистый.

---

## 4. Текущее управление контекстом (Compression)

### Механизм

Единственная стратегия — **суммаризация батчами** (opt-in через `AGENT_COMPRESSION=true`).

**Параметры:**
| Параметр | Default | Описание |
|----------|---------|----------|
| `AGENT_COMPRESSION` | false | вкл/выкл |
| `AGENT_TAIL_SIZE` | 20 | последних N сообщений не трогать |
| `AGENT_CHUNK_SIZE` | 10 | размер batch для суммаризации |
| `AGENT_SUMMARY_MODEL` | "" | модель для суммаризации (= основная если пусто) |

**Триггер:** `len(history) > TailSize + ChunkSize`

**Алгоритм (`compressIfNeeded`, agent.go:251):**
1. Вычислить `archiveEnd = len(history) - TailSize`
2. Пока `archiveEnd >= ChunkSize`:
   - Взять первые `ChunkSize` сообщений
   - Вызвать `summarize()` — отдельный API-запрос с промптом суммаризации
   - Сохранить summary в SQLite (`summaries` table)
   - Удалить chunk из in-memory history
   - Добавить summary text в `a.summaries[]`
3. Summaries вставляются в system prompt при каждом запросе:
   ```
   <conversation_summary>
   summary_1
   ---
   summary_2
   </conversation_summary>
   ```

**Загрузка при старте (`LoadHistory`, agent.go:44):**
- Если compression включена и есть summaries: загрузить summaries + messages с id > max(EndMsgID)
- Иначе: загрузить все messages

### Ограничения текущего подхода

- **Только одна стратегия** — суммаризация. Нет sliding window, нет key-value memory, нет веток.
- **Потеря информации** — суммаризация неизбежно теряет детали.
- **Дополнительные API-вызовы** — каждый batch = отдельный запрос к API (стоимость + задержка).
- **Жёсткая привязка** — стратегия зашита в `Agent` struct, нет интерфейса для подмены.

---

## 5. Ключевые компоненты

### Config (internal/config/config.go)

```go
type Config struct {
    APIKey, Model, SystemPrompt, DBPath, SummaryModel string
    MaxTokens, TailSize, ChunkSize                     int
    Temperature                                        *float64
    Timeout                                            time.Duration
    Streaming, CompressionEnabled                      bool
}
```

Валидация: обязательный API key, положительные числа, `TailSize >= ChunkSize`.

### Agent (internal/agent/agent.go)

```go
type Agent struct {
    client    anthropic.Client
    cfg       *config.Config
    history   []anthropic.MessageParam   // in-memory, мутабельный
    session   *stats.SessionStats
    store     *history.Store              // nil = без персистенции
    summaries []string                    // тексты суммаризаций
}
```

Ключевой факт: **стратегия управления контекстом жёстко вшита** в `compressIfNeeded()` и `buildParams()`. Нет интерфейса, нет абстракции.

### Store (internal/history/history.go)

**Схема БД:**
```sql
messages (id, role, content, message_json, created_at)
summaries (id, summary_text, start_msg_id, end_msg_id, msg_count, created_at)
```

Ключевые методы: `SaveMessage`, `LoadAll`, `LoadAfter(afterID)`, `SaveSummary`, `LoadSummaries`, `MessageIDAt(offset)`, `Clear`.

### Pricing (internal/pricing/)

Таблица цен с поиском по longest substring match:
```
claude-opus-4:     $5.00 / $25.00 за M токенов (input/output)
claude-sonnet-4:   $3.00 / $15.00
claude-haiku-4-5:  $1.00 / $5.00
claude-3-5-haiku:  $0.80 / $4.00
```

Все модели: контекстное окно 200,000 токенов.

### REPL (internal/repl/)

Slash-команды: `/help`, `/file <путь> [промпт]`, `/clear`, `/stats`, `/context`, `/showsummary`, `/exit`, `/quit`.

---

## 6. Анализ требований

Из `.features/requirements.md` — нужно реализовать 3 стратегии управления контекстом:

### Стратегия 1: Sliding Window

> Храните только последние N сообщений, всё остальное отбрасывайте.

**Текущее состояние:** Частично реализовано в compression (TailSize = sliding window хвост), но с суммаризацией вместо отбрасывания. Чистый sliding window без суммаризации отсутствует.

**Что нужно:**
- При включённой стратегии: хранить только последние N сообщений в `history`
- Старые сообщения просто отбрасываются (не суммаризируются)
- Параметр: размер окна (N)

### Стратегия 2: Sticky Facts / Key-Value Memory

> Введите отдельный блок "facts" (ключ-значение) для важных данных. Обновляйте facts после каждого сообщения. В запрос: facts + последние N сообщений.

**Текущее состояние:** Отсутствует полностью. Нет концепции "фактов", нет механизма извлечения и обновления.

**Что нужно:**
- Key-value хранилище фактов (в памяти + SQLite)
- Извлечение фактов из каждого user message (API-вызов или эвристика)
- Блок facts добавляется в system prompt аналогично summaries
- Sliding window для сообщений + facts для долговременной памяти

### Стратегия 3: Branching (ветки диалога)

> Сохраните checkpoint, создайте 2+ ветки, продолжите независимо, переключайтесь между ветками.

**Текущее состояние:** Отсутствует полностью. Нет концепции веток, checkpoints, переключения.

**Что нужно:**
- Checkpoints: сохранение состояния диалога в точке
- Ветки: fork от checkpoint, независимое продолжение
- Переключение: slash-команды для навигации по веткам
- Персистенция: хранение веток в SQLite

---

## 7. Точки расширения

### Где внедрять стратегии

1. **Agent struct** — добавить поле для текущей стратегии (интерфейс `ContextStrategy`)
2. **buildParams()** (agent.go:221) — стратегия определяет, что попадает в `params.Messages` и `params.System`
3. **compressIfNeeded()** (agent.go:251) — заменить на вызов стратегии (или noop для sliding window)
4. **LoadHistory()** (agent.go:44) — стратегия определяет, как загружать историю из БД
5. **Config** — добавить параметр `AGENT_STRATEGY` (sliding_window / sticky_facts / branching)
6. **REPL** — новые slash-команды для branching (/branch, /checkout, /branches, /checkpoint)
7. **Store** — новые таблицы для facts и branches

### Предлагаемый интерфейс

```go
type ContextStrategy interface {
    // Подготовить сообщения для отправки в API
    PrepareMessages(history []anthropic.MessageParam) []anthropic.MessageParam
    // Подготовить system prompt
    PrepareSystem(basePrompt string) []anthropic.TextBlockParam
    // Обработка после успешного ответа
    AfterResponse(ctx context.Context, userMsg, assistantMsg anthropic.MessageParam)
    // Загрузка состояния из Store
    LoadState(store *history.Store) error
    // Очистка состояния
    Clear(store *history.Store) error
}
```

### Совместимость с текущей архитектурой

Текущая compression — это частный случай стратегии. Её можно обернуть в `SummaryStrategy`, реализующую `ContextStrategy`. Рефакторинг будет обратно совместимым: если `AGENT_STRATEGY` не указана, поведение остаётся прежним.

---

## 8. Найденные проблемы

### Критические

| # | Проблема | Файл:строка | Описание |
|---|----------|-------------|----------|
| 1 | Потеря данных при ошибке persist | agent.go:272-276 | `a.history = a.history[ChunkSize:]` выполняется ДО проверки успеха `persistSummary()`. Если summary не сохранилась в БД, но chunk удалён из памяти — данные потеряны |
| 2 | Signal handler не закрывает БД | repl.go:40-44 | `os.Exit(0)` без `store.Close()` — WAL checkpoint может не выполниться |

### Средние

| # | Проблема | Файл:строка | Описание |
|---|----------|-------------|----------|
| 3 | Нет retry при 429 | agent.go:114 | Rate limit → ошибка без повторной попытки |
| 4 | Нет timeout на SQL | history.go | Все операции без `context.Context` — могут заблокировать REPL |
| 5 | Off-by-one в MessageIDAt | history.go:194 | При offset > числа строк — `sql.ErrNoRows`, но ошибка не обработана специально |

### Низкие

| # | Проблема | Файл:строка | Описание |
|---|----------|-------------|----------|
| 6 | Нет mutex на history/summaries | agent.go:23-26 | Single-threaded сейчас, но не thread-safe |
| 7 | Дублирование sendMessage / sendMessageStreaming | agent.go:106,141 | ~70% повторяющегося кода |
| 8 | Нет тестов | — | 0% coverage, нет *_test.go файлов |

---

## 9. Модель данных (SQLite)

### Текущие таблицы

```
messages
├── id           INTEGER PK AUTOINCREMENT
├── role         TEXT NOT NULL (user | assistant)
├── content      TEXT NOT NULL (человекочитаемый текст)
├── message_json TEXT NOT NULL (полная сериализация MessageParam)
└── created_at   DATETIME DEFAULT now

summaries
├── id           INTEGER PK AUTOINCREMENT
├── summary_text TEXT NOT NULL
├── start_msg_id INTEGER NOT NULL → messages.id
├── end_msg_id   INTEGER NOT NULL → messages.id
├── msg_count    INTEGER NOT NULL
└── created_at   DATETIME DEFAULT now
```

### Необходимые расширения для новых стратегий

**Для Sticky Facts:**
```sql
facts (id, key, value, source_msg_id, updated_at)
```

**Для Branching:**
```sql
branches (id, name, parent_branch_id, checkpoint_msg_id, created_at)
branch_messages (id, branch_id, message_id)  -- или добавить branch_id в messages
```

---

## 10. Конфигурация

### Текущие параметры

| Параметр | Тип | Default | Описание |
|----------|-----|---------|----------|
| `ANTHROPIC_API_KEY` | string | обязательный | API-ключ |
| `AGENT_MODEL` | string | claude-haiku-4-5 | Модель |
| `AGENT_MAX_TOKENS` | int | 512 | Макс. токенов ответа |
| `AGENT_TEMPERATURE` | float64 | nil (API default) | Температура |
| `AGENT_TIMEOUT` | duration | 60s | Таймаут запроса |
| `AGENT_SYSTEM_PROMPT` | string | "" | Системный промпт |
| `AGENT_STREAMING` | bool | true | Стриминг |
| `AGENT_DB_PATH` | string | history.db | Путь к SQLite |
| `AGENT_COMPRESSION` | bool | false | Сжатие контекста |
| `AGENT_TAIL_SIZE` | int | 20 | Хвост (не сжимать) |
| `AGENT_CHUNK_SIZE` | int | 10 | Batch суммаризации |
| `AGENT_SUMMARY_MODEL` | string | "" | Модель суммаризации |

### Необходимые новые параметры

| Параметр | Тип | Описание |
|----------|-----|----------|
| `AGENT_STRATEGY` | string | Стратегия: `summary` (default), `sliding_window`, `sticky_facts`, `branching` |
| `AGENT_WINDOW_SIZE` | int | Размер окна для sliding window |
| `AGENT_FACTS_MODEL` | string | Модель для извлечения фактов |

CLI-флаги: `-strategy`, `-window-size`.

---

## 11. Выводы

1. **Архитектура чистая**, но стратегия контекста жёстко вшита в Agent — нужен интерфейс `ContextStrategy`
2. **SQLite persistence надёжна** (WAL, параметризованные запросы), но нужны новые таблицы
3. **REPL расширяем** — добавление slash-команд тривиально
4. **Config расширяем** — паттерн env > .env > defaults уже на месте
5. **Главный риск** — баг с потерей данных при compression (agent.go:276), нужно исправить до расширения
6. **Нет тестов** — перед рефакторингом стоит добавить хотя бы unit-тесты для Agent и Store
