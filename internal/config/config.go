package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config содержит всю конфигурацию агента.
type Config struct {
	APIKey       string
	Model        string
	MaxTokens    int
	Temperature  *float64
	Timeout      time.Duration
	SystemPrompt string
	Streaming    bool
	DBPath       string

	// Компрессия контекста (для стратегии summary)
	CompressionEnabled bool   // AGENT_COMPRESSION, default: false
	TailSize           int    // AGENT_TAIL_SIZE, default: 20
	ChunkSize          int    // AGENT_CHUNK_SIZE, default: 10
	SummaryModel       string // AGENT_SUMMARY_MODEL, default: "" (= основная модель)

	// Стратегия управления контекстом
	Strategy   string // AGENT_STRATEGY: "summary" (default), "sliding_window", "sticky_facts", "branching"
	WindowSize int    // AGENT_WINDOW_SIZE: размер окна для sliding_window и sticky_facts, default: 20
	FactsModel string // AGENT_FACTS_MODEL: модель для извлечения фактов, default: "" (= основная)
}

const (
	defaultModel              = "claude-haiku-4-5"
	defaultMaxTokens          = 512
	defaultTimeout            = 60 * time.Second
	defaultStreaming           = true
	defaultDBPath             = "history.db"
	defaultCompressionEnabled = false
	defaultTailSize           = 20
	defaultChunkSize          = 10
	defaultStrategy           = "summary"
	defaultWindowSize         = 20
)

// Load загружает конфигурацию: сначала .env, потом переменные окружения.
// Приоритет: env vars > .env > дефолты.
func Load() (*Config, error) {
	if err := LoadDotenv(".env"); err != nil {
		return nil, fmt.Errorf("ошибка загрузки .env: %w", err)
	}

	apiKey := os.Getenv("ANTHROPIC_API_KEY")
	if apiKey == "" {
		return nil, fmt.Errorf(
			"переменная ANTHROPIC_API_KEY не задана\n" +
				"Создайте файл .env с ключом API или установите переменную окружения",
		)
	}

	model := envDefault("AGENT_MODEL", defaultModel)

	maxTokens := defaultMaxTokens
	if v := os.Getenv("AGENT_MAX_TOKENS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("неверное значение AGENT_MAX_TOKENS=%q: ожидается положительное число", v)
		}
		maxTokens = n
	}

	var temperature *float64
	if v := os.Getenv("AGENT_TEMPERATURE"); v != "" {
		t, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return nil, fmt.Errorf("неверное значение AGENT_TEMPERATURE=%q: %w", v, err)
		}
		temperature = &t
	}

	timeout := defaultTimeout
	if v := os.Getenv("AGENT_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("неверное значение AGENT_TIMEOUT=%q: %w", v, err)
		}
		timeout = d
	}

	systemPrompt := os.Getenv("AGENT_SYSTEM_PROMPT")

	streaming := defaultStreaming
	if v := os.Getenv("AGENT_STREAMING"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("неверное значение AGENT_STREAMING=%q: ожидается true/false", v)
		}
		streaming = b
	}

	dbPath := envDefault("AGENT_DB_PATH", defaultDBPath)

	compressionEnabled := defaultCompressionEnabled
	if v := os.Getenv("AGENT_COMPRESSION"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("неверное значение AGENT_COMPRESSION=%q: ожидается true/false", v)
		}
		compressionEnabled = b
	}

	tailSize := defaultTailSize
	if v := os.Getenv("AGENT_TAIL_SIZE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("неверное значение AGENT_TAIL_SIZE=%q: ожидается положительное число", v)
		}
		tailSize = n
	}

	chunkSize := defaultChunkSize
	if v := os.Getenv("AGENT_CHUNK_SIZE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("неверное значение AGENT_CHUNK_SIZE=%q: ожидается положительное число", v)
		}
		chunkSize = n
	}

	if tailSize < chunkSize {
		return nil, fmt.Errorf("AGENT_TAIL_SIZE (%d) должен быть >= AGENT_CHUNK_SIZE (%d)", tailSize, chunkSize)
	}

	summaryModel := os.Getenv("AGENT_SUMMARY_MODEL")

	strat := envDefault("AGENT_STRATEGY", defaultStrategy)
	validStrategies := map[string]bool{
		"summary": true, "sliding_window": true, "sticky_facts": true, "branching": true,
	}
	if !validStrategies[strat] {
		return nil, fmt.Errorf("неизвестная стратегия AGENT_STRATEGY=%q: допустимые значения: summary, sliding_window, sticky_facts, branching", strat)
	}

	windowSize := defaultWindowSize
	if v := os.Getenv("AGENT_WINDOW_SIZE"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("неверное значение AGENT_WINDOW_SIZE=%q: ожидается положительное число", v)
		}
		windowSize = n
	}

	factsModel := os.Getenv("AGENT_FACTS_MODEL")

	return &Config{
		APIKey:             apiKey,
		Model:              model,
		MaxTokens:          maxTokens,
		Temperature:        temperature,
		Timeout:            timeout,
		SystemPrompt:       systemPrompt,
		Streaming:          streaming,
		DBPath:             dbPath,
		CompressionEnabled: compressionEnabled,
		TailSize:           tailSize,
		ChunkSize:          chunkSize,
		SummaryModel:       summaryModel,
		Strategy:           strat,
		WindowSize:         windowSize,
		FactsModel:         factsModel,
	}, nil
}

func envDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
