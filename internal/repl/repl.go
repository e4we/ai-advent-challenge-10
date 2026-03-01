package repl

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"ai-advent-challenge-10/internal/agent"
	"ai-advent-challenge-10/internal/config"
	"ai-advent-challenge-10/internal/history"
	"ai-advent-challenge-10/internal/strategy"
)

// Run запускает интерактивный REPL-цикл.
func Run(cfg *config.Config, strat strategy.ContextStrategy) {
	store, err := history.Open(cfg.DBPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось открыть БД истории: %v\n", err)
	}
	if store != nil {
		defer store.Close()
	}

	ag := agent.New(cfg, store, strat)

	if err := ag.LoadHistory(); err != nil {
		fmt.Fprintf(os.Stderr, "Предупреждение: не удалось загрузить историю: %v\n", err)
	} else if ag.HistoryLen() > 0 {
		fmt.Printf("Восстановлена история диалога (%d сообщений).\n", ag.HistoryLen())
	}

	printBanner(cfg, ag.StrategyName())

	// Graceful shutdown: перехватываем Ctrl+C и SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\n\nЗавершение сессии...")
		fmt.Println(ag.SessionStats().FormatSession())
		os.Exit(0)
	}()

	ctx := context.Background()
	reader := bufio.NewReader(os.Stdin)

	for {
		fmt.Print("\nYou> ")
		line, err := reader.ReadString('\n')
		if err != nil {
			// EOF (Ctrl+D) — завершение
			fmt.Println("\nЗавершение сессии...")
			fmt.Println(ag.SessionStats().FormatSession())
			return
		}

		input := strings.TrimSpace(line)
		if input == "" {
			continue
		}

		// Обработка slash-команд
		if strings.HasPrefix(input, "/") {
			if handleCommand(ctx, input, ag, cfg) {
				return
			}
			continue
		}

		// Отправка запроса агенту
		fmt.Print("\nAssistant> ")
		if cfg.Streaming {
			reqStats, err := ag.SendStreaming(ctx, input, os.Stdout)
			fmt.Println() // перенос строки после стриминга
			if err != nil {
				fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
				continue
			}
			fmt.Println(reqStats.FormatRequest())
		} else {
			text, reqStats, err := ag.Send(ctx, input)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
				continue
			}
			fmt.Println(text)
			fmt.Println(reqStats.FormatRequest())
		}
	}
}

// handleCommand обрабатывает slash-команды.
// Возвращает true если REPL должен завершиться.
func handleCommand(ctx context.Context, input string, ag *agent.Agent, cfg *config.Config) bool {
	parts := strings.Fields(input)
	if len(parts) == 0 {
		return false
	}

	switch parts[0] {
	case "/exit", "/quit":
		fmt.Println("Завершение сессии...")
		fmt.Println(ag.SessionStats().FormatSession())
		return true

	case "/clear":
		if err := ag.ClearHistory(); err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка очистки истории в БД: %v\n", err)
		}
		fmt.Println("История диалога очищена.")

	case "/stats":
		sess := ag.SessionStats()
		if sess.Requests == 0 {
			fmt.Println("Нет запросов в текущей сессии.")
		} else {
			fmt.Println(sess.FormatSession())
		}

	case "/context":
		printContext(ag.ContextInfo())

	case "/file":
		handleFileCommand(ctx, parts, ag, cfg)

	case "/showsummary":
		if !ag.IsSummaryStrategy() {
			fmt.Printf("Команда /showsummary доступна только при стратегии 'summary'. Текущая стратегия: %s\n", ag.StrategyName())
		} else {
			printSummaries(ag.Summaries())
		}

	case "/checkpoint":
		name := ""
		if len(parts) > 1 {
			name = parts[1]
		}
		if err := ag.Checkpoint(name); err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
		} else {
			fmt.Println("Checkpoint создан.")
		}

	case "/branch":
		if len(parts) < 2 {
			fmt.Println("Использование: /branch <имя>")
		} else {
			if err := ag.Branch(parts[1]); err != nil {
				fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
			} else {
				fmt.Printf("Ветка %q создана. Переключено на неё.\n", parts[1])
			}
		}

	case "/branches":
		names, current := ag.Branches()
		if names == nil {
			fmt.Println("Стратегия branching не активна.")
		} else if len(names) == 0 {
			fmt.Println("Нет веток. Создайте checkpoint с помощью /checkpoint.")
		} else {
			sort.Strings(names)
			fmt.Println("Ветки:")
			for _, name := range names {
				marker := "  "
				if name == current {
					marker = "* "
				}
				fmt.Printf("  %s%s\n", marker, name)
			}
		}

	case "/checkout":
		if len(parts) < 2 {
			fmt.Println("Использование: /checkout <имя>")
		} else {
			if err := ag.Checkout(parts[1]); err != nil {
				fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
			} else {
				fmt.Printf("Переключено на ветку %q.\n", parts[1])
			}
		}

	case "/help":
		printHelp(ag.StrategyName())

	default:
		fmt.Printf("Неизвестная команда: %s\nВведите /help для справки.\n", parts[0])
	}

	return false
}

// handleFileCommand обрабатывает команду /file <путь> [промпт].
func handleFileCommand(ctx context.Context, parts []string, ag *agent.Agent, cfg *config.Config) {
	if len(parts) < 2 {
		fmt.Println("Использование: /file <путь> [промпт]")
		fmt.Println("Примеры:")
		fmt.Println("  /file main.go Объясни этот код")
		fmt.Println("  /file document.pdf Сделай краткое изложение")
		return
	}

	filePath := parts[1]
	prompt := ""
	if len(parts) > 2 {
		prompt = strings.Join(parts[2:], " ")
	}

	msg, err := buildFileMessage(filePath, prompt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
		return
	}

	fmt.Print("\nAssistant> ")
	if cfg.Streaming {
		reqStats, err := ag.SendMessageStreaming(ctx, msg, os.Stdout)
		fmt.Println()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
			return
		}
		fmt.Println(reqStats.FormatRequest())
	} else {
		text, reqStats, err := ag.SendMessage(ctx, msg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Ошибка: %v\n", err)
			return
		}
		fmt.Println(text)
		fmt.Println(reqStats.FormatRequest())
	}
}

func printBanner(cfg *config.Config, strategyName string) {
	streaming := "вкл"
	if !cfg.Streaming {
		streaming = "выкл"
	}

	tempStr := "по умолчанию"
	if cfg.Temperature != nil {
		tempStr = fmt.Sprintf("%.2f", *cfg.Temperature)
	}

	sysStr := "(нет)"
	if cfg.SystemPrompt != "" {
		if len(cfg.SystemPrompt) > 40 {
			sysStr = cfg.SystemPrompt[:37] + "..."
		} else {
			sysStr = cfg.SystemPrompt
		}
	}

	fmt.Println("╔══════════════════════════════════════════╗")
	fmt.Println("║          Claude CLI Agent v1.0           ║")
	fmt.Println("╚══════════════════════════════════════════╝")
	fmt.Printf("Модель:          %s\n", cfg.Model)
	fmt.Printf("Макс. токены:    %d\n", cfg.MaxTokens)
	fmt.Printf("Температура:     %s\n", tempStr)
	fmt.Printf("Таймаут:         %s\n", cfg.Timeout)
	fmt.Printf("Стриминг:        %s\n", streaming)
	fmt.Printf("Системный пр.:   %s\n", sysStr)
	fmt.Printf("Стратегия:       %s\n", strategyName)

	if strategyName == "summary" && cfg.CompressionEnabled {
		fmt.Printf("Компрессия:      вкл (tail=%d, chunk=%d)\n", cfg.TailSize, cfg.ChunkSize)
	}

	fmt.Println()
	fmt.Println("Введите запрос или /help для справки.")
}

func printHelp(strategyName string) {
	fmt.Println("Доступные команды:")
	fmt.Println("  /help                  — показать эту справку")
	fmt.Println("  /file <путь> [промпт]  — отправить файл (текст/PDF) в контекст")
	fmt.Println("  /clear                 — очистить историю диалога")
	fmt.Println("  /stats                 — показать статистику сессии")
	fmt.Println("  /context               — показать использование контекстного окна")
	fmt.Println("  /showsummary           — показать содержимое summaries (только для summary)")
	fmt.Println("  /exit                  — выйти из программы")

	if strategyName == "branching" {
		fmt.Println()
		fmt.Println("Команды ветвления (branching):")
		fmt.Println("  /checkpoint [имя]      — создать точку ветвления")
		fmt.Println("  /branch <имя>          — создать ветку от последнего checkpoint")
		fmt.Println("  /branches              — показать список веток")
		fmt.Println("  /checkout <имя>        — переключиться на ветку")
	}
}

// printSummaries выводит содержимое summaries компрессии.
func printSummaries(summaries []string) {
	if len(summaries) == 0 {
		fmt.Println("Нет summaries. Компрессия ещё не выполнялась.")
		return
	}
	fmt.Println()
	fmt.Printf("Summaries (%d):\n", len(summaries))
	fmt.Println("───────────────────────────────────────")
	for i, s := range summaries {
		fmt.Printf("[%d] %s\n", i+1, s)
		if i < len(summaries)-1 {
			fmt.Println("---")
		}
	}
	fmt.Println()
}

// printContext выводит визуальную разбивку использования контекстного окна.
func printContext(info *agent.ContextInfo) {
	fmt.Println()
	fmt.Println("Использование контекста")
	fmt.Println("───────────────────────────────────────")
	fmt.Printf("Модель:    %s\n", info.Model)
	fmt.Printf("Стратегия: %s\n", agent.FormatStrategyInfo(info.StrategyInfo))

	if info.WindowKnown {
		fmt.Printf("Окно:      %s токенов\n", formatTokenCount(info.ContextWindow))
	} else {
		fmt.Println("Окно:      неизвестно")
	}

	// Дополнительные строки от стратегии
	for _, line := range info.StrategyInfo.ExtraLines {
		fmt.Printf("           %s\n", line)
	}

	fmt.Println()

	prefix := "~"
	if info.HasAccurateTotal {
		prefix = ""
	}

	total := info.TotalScaled

	if info.SystemPromptScaled > 0 {
		printComponent("Системный промпт", info.SystemPromptScaled, total, prefix)
	}
	if info.CompressionActive {
		label := fmt.Sprintf("Summaries (x%d, %d сжато)", info.SummaryCount, info.CompressedMsgCount)
		printComponent(label, info.SummaryScaled, total, prefix)
	}
	if info.UserMsgCount > 0 {
		label := fmt.Sprintf("Сообщения (user x%d)", info.UserMsgCount)
		printComponent(label, info.UserMessagesScaled, total, prefix)
	}
	if info.AssistantMsgCount > 0 {
		label := fmt.Sprintf("Сообщения (asst x%d)", info.AssistantMsgCount)
		printComponent(label, info.AssistantMsgScaled, total, prefix)
	}

	if total == 0 {
		fmt.Println("  Контекст пуст. Начните диалог.")
	}

	fmt.Println()

	if info.WindowKnown && info.ContextWindow > 0 {
		pct := float64(total) / float64(info.ContextWindow) * 100
		bar := renderBar(pct, 36)
		fmt.Printf("  %s %.1f%%\n", bar, pct)
		fmt.Printf("  Использовано: %s%s / %s токенов\n",
			prefix, formatTokenCount(total), formatTokenCount(info.ContextWindow))
		remaining := info.ContextWindow - total
		if remaining < 0 {
			remaining = 0
		}
		fmt.Printf("  Осталось:     %s%s токенов\n", prefix, formatTokenCount(remaining))
	} else {
		fmt.Printf("  Использовано: %s%s токенов\n", prefix, formatTokenCount(total))
	}

	fmt.Println()
}

// printComponent выводит строку компонента с мини-баром.
func printComponent(label string, tokens, total int, prefix string) {
	pct := 0.0
	if total > 0 {
		pct = float64(tokens) / float64(total) * 100
	}
	bar := renderBar(pct, 16)
	fmt.Printf("  %-26s %s %s%s т\n", label, bar, prefix, formatTokenCount(tokens))
}

// renderBar рисует ASCII-полосу прогресса.
func renderBar(pct float64, width int) string {
	filled := int(pct / 100.0 * float64(width))
	if filled > width {
		filled = width
	}
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + "]"
}

// formatTokenCount форматирует число с разделителями тысяч (пробел).
func formatTokenCount(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var result []byte
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result = append(result, ' ')
		}
		result = append(result, byte(c))
	}
	return string(result)
}
