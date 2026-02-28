# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project

Go CLI-приложение — интерактивный REPL-чат с Claude API (Anthropic). Поддерживает стриминг, персистентную историю в SQLite, автоматическое сжатие контекста, загрузку файлов, отслеживание стоимости.

Модуль: `ai-advent-challenge-10` (в go.mod), Go 1.25.0.

## Build & Run

```bash
# Сборка
go build -o agent main.go

# Запуск (конфигурация из .env)
./agent

# С переопределением параметров
./agent -model claude-opus-4 -max-tokens 1024 -no-streaming
```

Тестов в проекте нет.

## Architecture

```
main.go                    — точка входа, парсинг CLI-флагов
internal/
  config/
    config.go              — загрузка конфигурации (CLI > env > .env > defaults)
    dotenv.go              — парсер .env файлов
  agent/
    agent.go               — ядро: Agent struct, Send/SendStreaming, сжатие контекста
    context.go             — анализ и визуализация контекстного окна (ASCII)
  repl/
    repl.go                — REPL-цикл, обработка slash-команд
    file.go                — загрузка файлов (текст/PDF, лимит 10 MB)
  history/
    history.go             — SQLite-персистенция (таблицы messages + summaries, WAL mode)
  stats/
    stats.go               — статистика сессии (latency, токены, стоимость)
  pricing/
    pricing.go             — таблица цен моделей
    context.go             — таблица размеров контекстных окон
```

**Поток данных**: User Input → REPL → Agent.Send() → buildParams() (system + summaries + history) → Anthropic API → persistMessages() → compressIfNeeded() → stats.Add() → Display

**Сжатие контекста**: когда len(history) > TailSize + ChunkSize, старые сообщения суммаризируются батчами по ChunkSize, последние TailSize сообщений сохраняются как есть. Саммари хранятся в SQLite и добавляются как system prompt при запросах.

## Key Dependencies

- `github.com/anthropics/anthropic-sdk-go` — клиент Anthropic API
- `modernc.org/sqlite` — чистая Go-реализация SQLite

## Configuration

Приоритет: CLI flags > env vars > `.env` file > defaults. Ключевые параметры:

- `ANTHROPIC_API_KEY` — обязательный
- `AGENT_MODEL` (default: `claude-haiku-4-5`), `AGENT_MAX_TOKENS` (512), `AGENT_TIMEOUT` (60s)
- `AGENT_COMPRESSION` (false), `AGENT_TAIL_SIZE` (20), `AGENT_CHUNK_SIZE` (10)
- `AGENT_DB_PATH` (history.db), `AGENT_STREAMING` (true)

## Conventions

- UI и комментарии на русском языке
- Ошибки — user-facing строки на русском, warnings в stderr
- Оценка токенов: 1 rune ≈ 1 token (для визуализации; точный подсчёт — из API response)
- Graceful shutdown при Ctrl+C/SIGTERM с выводом итоговой статистики
