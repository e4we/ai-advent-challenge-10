package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"ai-advent-challenge-10/internal/config"
	"ai-advent-challenge-10/internal/repl"
	"ai-advent-challenge-10/internal/strategy"
)

func main() {
	fModel := flag.String("model", "", "модель (напр. claude-haiku-4-5)")
	fMaxTokens := flag.Int("max-tokens", 0, "максимальное количество токенов ответа")
	fTemperature := flag.Float64("temperature", -1, "температура генерации (0.0–1.0)")
	fTimeout := flag.Int("timeout", 0, "таймаут запроса в секундах (напр. 60)")
	fSystem := flag.String("system", "", "системный промпт")
	fNoStreaming := flag.Bool("no-streaming", false, "отключить стриминг ответа")
	fNoCompression := flag.Bool("no-compression", false, "отключить компрессию контекста")
	fStrategy := flag.String("strategy", "", "стратегия контекста: summary, sliding_window, sticky_facts, branching")
	fWindowSize := flag.Int("window-size", 0, "размер окна сообщений для sliding_window и sticky_facts")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Использование: %s [флаги]\n\nФлаги:\n", os.Args[0])
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nAPI-ключ задаётся через ANTHROPIC_API_KEY (env или .env файл).\n")
	}
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка конфигурации: %v\n", err)
		os.Exit(1)
	}

	// Применяем только явно переданные флаги (перекрывают env vars)
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "model":
			cfg.Model = *fModel
		case "max-tokens":
			cfg.MaxTokens = *fMaxTokens
		case "temperature":
			t := *fTemperature
			cfg.Temperature = &t
		case "timeout":
			cfg.Timeout = time.Duration(*fTimeout) * time.Second
		case "system":
			cfg.SystemPrompt = *fSystem
		case "no-streaming":
			cfg.Streaming = !*fNoStreaming
		case "no-compression":
			cfg.CompressionEnabled = !*fNoCompression
		case "strategy":
			cfg.Strategy = *fStrategy
		case "window-size":
			cfg.WindowSize = *fWindowSize
		}
	})

	// Валидация после применения CLI-флагов
	validStrategies := map[string]bool{
		"summary": true, "sliding_window": true, "sticky_facts": true, "branching": true,
	}
	if !validStrategies[cfg.Strategy] {
		fmt.Fprintf(os.Stderr, "Ошибка: неизвестная стратегия %q. Допустимые: summary, sliding_window, sticky_facts, branching\n", cfg.Strategy)
		os.Exit(1)
	}
	if cfg.WindowSize <= 0 {
		fmt.Fprintf(os.Stderr, "Ошибка: AGENT_WINDOW_SIZE должен быть положительным числом\n")
		os.Exit(1)
	}

	// Фабрика стратегий
	strat := buildStrategy(cfg)

	repl.Run(cfg, strat)
}

// buildStrategy создаёт стратегию управления контекстом по конфигурации.
func buildStrategy(cfg *config.Config) strategy.ContextStrategy {
	switch cfg.Strategy {
	case "sliding_window":
		return strategy.NewSlidingWindow(cfg.WindowSize)
	case "sticky_facts":
		return strategy.NewStickyFacts(cfg.WindowSize, cfg.FactsModel)
	case "branching":
		return strategy.NewBranching()
	default: // "summary"
		return strategy.NewSummaryStrategy(cfg.CompressionEnabled, cfg.TailSize, cfg.ChunkSize)
	}
}
