package repl

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go"
)

const maxFileSize = 10 * 1024 * 1024 // 10 МБ

// buildFileMessage читает файл с диска и строит MessageParam для отправки в API.
// Поддерживает текстовые файлы и PDF.
func buildFileMessage(filePath, prompt string) (anthropic.MessageParam, error) {
	var zero anthropic.MessageParam

	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return zero, fmt.Errorf("файл не найден: %s", filePath)
		}
		return zero, fmt.Errorf("ошибка доступа к файлу: %v", err)
	}
	if info.IsDir() {
		return zero, fmt.Errorf("указан путь к директории: %s", filePath)
	}
	if info.Size() > maxFileSize {
		return zero, fmt.Errorf("файл слишком большой: %s (%.1f МБ, максимум 10 МБ)",
			filePath, float64(info.Size())/(1024*1024))
	}

	data, err := os.ReadFile(filePath)
	if err != nil {
		return zero, fmt.Errorf("ошибка чтения файла: %v", err)
	}

	fileName := filepath.Base(filePath)
	isPDF := strings.EqualFold(filepath.Ext(filePath), ".pdf")

	if prompt == "" {
		prompt = "Файл: " + fileName
	}

	textBlock := anthropic.NewTextBlock(prompt)

	var docBlock anthropic.ContentBlockParamUnion
	if isPDF {
		encoded := base64.StdEncoding.EncodeToString(data)
		docBlock = anthropic.ContentBlockParamUnion{
			OfDocument: &anthropic.DocumentBlockParam{
				Source: anthropic.DocumentBlockParamSourceUnion{
					OfBase64: &anthropic.Base64PDFSourceParam{
						Data: encoded,
					},
				},
				Title: anthropic.String(fileName),
			},
		}
	} else {
		if !utf8.Valid(data) {
			return zero, fmt.Errorf("файл содержит бинарные данные: %s", filePath)
		}
		docBlock = anthropic.ContentBlockParamUnion{
			OfDocument: &anthropic.DocumentBlockParam{
				Source: anthropic.DocumentBlockParamSourceUnion{
					OfText: &anthropic.PlainTextSourceParam{
						Data: string(data),
					},
				},
				Title: anthropic.String(fileName),
			},
		}
	}

	return anthropic.NewUserMessage(textBlock, docBlock), nil
}
