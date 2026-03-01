# Claude CLI Agent

Интерактивный REPL-чат с Claude API (Anthropic) в терминале. Написан на Go.

Поддерживает стриминг ответов, персистентную историю в SQLite, несколько стратегий управления контекстом, загрузку файлов и отслеживание стоимости запросов.

## Возможности

- Стриминг ответов в реальном времени
- Персистентная история диалогов в SQLite (WAL mode)
- 4 стратегии управления контекстом: summary, sliding window, sticky facts, branching
- Автоматическое сжатие контекста (суммаризация старых сообщений)
- Загрузка файлов в контекст (текст и PDF, до 10 МБ)
- Визуализация использования контекстного окна (ASCII)
- Статистика сессии: latency, токены, стоимость
- Graceful shutdown с выводом итоговой статистики
- Конфигурация через CLI-флаги, переменные окружения и `.env` файл

## Требования

- Go 1.25+
- API-ключ Anthropic (`ANTHROPIC_API_KEY`)

## Установка и запуск

```bash
# Клонирование и сборка
git clone <repo-url>
cd ai-advent-challenge-10
go build -o agent main.go

# Создайте .env файл с API-ключом
echo "ANTHROPIC_API_KEY=sk-ant-..." > .env

# Запуск
./agent
```

## Использование

После запуска открывается интерактивный REPL:

```
╔══════════════════════════════════════════╗
║          Claude CLI Agent v1.0           ║
╚══════════════════════════════════════════╝
Модель:          claude-haiku-4-5
Стратегия:       summary

You> Привет! Расскажи о себе.

Assistant> ...
```

### Slash-команды

| Команда | Описание |
|---------|----------|
| `/help` | Показать справку |
| `/file <путь> [промпт]` | Загрузить файл (текст/PDF) в контекст |
| `/clear` | Очистить историю диалога |
| `/stats` | Статистика сессии (токены, стоимость, latency) |
| `/context` | Визуализация использования контекстного окна |
| `/showsummary` | Показать summaries (только стратегия summary) |
| `/exit` | Завершить сессию |

При стратегии `branching` доступны дополнительные команды:

| Команда | Описание |
|---------|----------|
| `/checkpoint [имя]` | Создать точку ветвления |
| `/branch <имя>` | Создать ветку от последнего checkpoint |
| `/branches` | Список веток |
| `/checkout <имя>` | Переключиться на ветку |

## Конфигурация

Приоритет: **CLI-флаги > переменные окружения > `.env` файл > значения по умолчанию**.

### CLI-флаги

```bash
./agent -model claude-opus-4 -max-tokens 1024 -no-streaming
./agent -strategy sliding_window -window-size 30
./agent -system "Ты полезный ассистент" -temperature 0.7
```

| Флаг | Описание |
|------|----------|
| `-model` | Модель Claude |
| `-max-tokens` | Максимум токенов в ответе |
| `-temperature` | Температура генерации (0.0–1.0) |
| `-timeout` | Таймаут запроса в секундах |
| `-system` | Системный промпт |
| `-no-streaming` | Отключить стриминг |
| `-no-compression` | Отключить компрессию контекста |
| `-strategy` | Стратегия контекста |
| `-window-size` | Размер окна сообщений |

### Переменные окружения

| Переменная | По умолчанию | Описание |
|------------|-------------|----------|
| `ANTHROPIC_API_KEY` | — | API-ключ Anthropic (обязательный) |
| `AGENT_MODEL` | `claude-haiku-4-5` | Модель Claude |
| `AGENT_MAX_TOKENS` | `512` | Максимум токенов в ответе |
| `AGENT_TEMPERATURE` | — | Температура генерации |
| `AGENT_TIMEOUT` | `60s` | Таймаут запроса |
| `AGENT_SYSTEM_PROMPT` | — | Системный промпт |
| `AGENT_STREAMING` | `true` | Стриминг ответов |
| `AGENT_DB_PATH` | `history.db` | Путь к файлу БД |
| `AGENT_COMPRESSION` | `false` | Компрессия контекста (для summary) |
| `AGENT_TAIL_SIZE` | `20` | Кол-во последних сообщений без сжатия |
| `AGENT_CHUNK_SIZE` | `10` | Размер батча для суммаризации |
| `AGENT_SUMMARY_MODEL` | — | Модель для суммаризации (по умолчанию = основная) |
| `AGENT_STRATEGY` | `summary` | Стратегия управления контекстом |
| `AGENT_WINDOW_SIZE` | `20` | Размер окна для sliding_window / sticky_facts |
| `AGENT_FACTS_MODEL` | — | Модель для извлечения фактов (sticky_facts) |

## Стратегии управления контекстом

### `summary` (по умолчанию)

Классическая стратегия с суммаризацией. Когда история превышает `TailSize + ChunkSize`, старые сообщения сжимаются в summaries батчами по `ChunkSize`. Последние `TailSize` сообщений остаются без изменений. Summaries добавляются в system prompt.

```bash
# По умолчанию сжатие выключено — история растёт без ограничений
./agent

# Включить сжатие с параметрами по умолчанию (tail=20, chunk=10)
./agent -strategy summary
AGENT_COMPRESSION=true

# Настроить параметры сжатия
AGENT_COMPRESSION=true AGENT_TAIL_SIZE=30 AGENT_CHUNK_SIZE=15 ./agent

# Использовать дешёвую модель для суммаризации
AGENT_COMPRESSION=true AGENT_SUMMARY_MODEL=claude-haiku-4-5 ./agent -model claude-sonnet-4-5
```

Команда `/showsummary` показывает накопленные summaries.

### `sliding_window`

Хранит только последние N сообщений (`WindowSize`). Простая и предсказуемая стратегия без дополнительных API-вызовов. Старые сообщения просто отбрасываются.

```bash
# Окно из 20 последних сообщений (по умолчанию)
./agent -strategy sliding_window

# Увеличить окно до 50 сообщений
./agent -strategy sliding_window -window-size 50

# Через переменные окружения
AGENT_STRATEGY=sliding_window AGENT_WINDOW_SIZE=50 ./agent
```

### `sticky_facts`

Извлекает ключевые факты из диалога с помощью LLM и сохраняет их в БД. Окно сообщений ограничено `WindowSize`, но факты сохраняются между запросами и добавляются в контекст. Это позволяет «помнить» важную информацию даже после того, как сообщения вышли за пределы окна.

```bash
# С параметрами по умолчанию
./agent -strategy sticky_facts

# Увеличить окно и задать отдельную модель для извлечения фактов
./agent -strategy sticky_facts -window-size 30
AGENT_FACTS_MODEL=claude-haiku-4-5

# Через переменные окружения
AGENT_STRATEGY=sticky_facts AGENT_WINDOW_SIZE=30 AGENT_FACTS_MODEL=claude-haiku-4-5 ./agent
```

### `branching`

Позволяет создавать checkpoint'ы и ветки диалога. Можно вернуться к любому checkpoint и продолжить разговор в другом направлении — удобно для экспериментов с разными вариантами промптов.

```bash
./agent -strategy branching
```

Пример сессии:

```
You> Напиши функцию сортировки на Python

Assistant> def sort_list(items): ...

You> /checkpoint v1
Checkpoint создан.

You> /branch быстрая-сортировка
Ветка "быстрая-сортировка" создана. Переключено на неё.

You> Перепиши с использованием quicksort

Assistant> def quicksort(items): ...

You> /checkout v1
Переключено на ветку "v1".

You> Перепиши с использованием mergesort

Assistant> def mergesort(items): ...

You> /branches
Ветки:
  * v1
    быстрая-сортировка
```

## Архитектура

```
main.go                    — точка входа, фабрика стратегий
internal/
  config/
    config.go              — загрузка конфигурации
    dotenv.go              — парсер .env файлов
  agent/
    agent.go               — ядро: Send/SendStreaming, управление контекстом
    context.go             — анализ и визуализация контекстного окна
  repl/
    repl.go                — REPL-цикл, slash-команды
    file.go                — загрузка файлов (текст/PDF)
  history/
    history.go             — SQLite-персистенция (WAL mode)
  strategy/
    strategy.go            — интерфейс ContextStrategy
    summary.go             — SummaryStrategy
    sliding_window.go      — SlidingWindow
    sticky_facts.go        — StickyFacts
    branching.go           — Branching
  stats/
    stats.go               — статистика сессии
  pricing/
    pricing.go             — таблица цен моделей
    context.go             — размеры контекстных окон
```

**Поток данных:**

```
User Input → REPL → Agent.Send() → buildParams() → Anthropic API
         → persistMessages() → strategy.AfterResponse() → stats.Add() → Display
```

## Зависимости

- [anthropic-sdk-go](https://github.com/anthropics/anthropic-sdk-go) — официальный Go SDK для Anthropic API
- [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) — чистая Go-реализация SQLite (без CGO)

## Лицензия

MIT
