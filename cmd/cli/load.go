package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
	"github.com/google/uuid"
	"github.com/urfave/cli/v3"
)

func (c *client) load(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() != 1 {
		return usage("Использование — meetings load [--key ключ] <path>")
	}
	key := cmd.String("key")
	if !cmd.IsSet("key") {
		id, err := uuid.NewRandom()
		if err != nil {
			return &cliError{Code: "key_generation", Message: "Не удалось создать ключ загрузки."}
		}
		key = id.String()
	} else if key == "" || !utf8.ValidString(key) || key != strings.TrimSpace(key) || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return usage("Укажите непустой --key в UTF-8 без пробелов по краям и управляющих символов.")
	}
	path := cmd.Args().First()
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return &cliError{Code: "file", Message: fmt.Sprintf("Нужен существующий непустой файл %q.", path)}
	}
	file, err := os.Open(path)
	if err != nil {
		return &cliError{Code: "file", Message: fmt.Sprintf("Не удалось открыть файл %q.", path)}
	}
	defer file.Close()

	var result struct {
		api.Upload
		Key string `json:"key"`
	}
	// Сервер мог сохранить запись до обрыва связи. При повторе читаем
	// файл с начала и отправляем тот же ключ.
	for attempt := 0; ; attempt++ {
		body := io.NewSectionReader(file, 0, info.Size())
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url+"/meetings", body)
		if err != nil {
			return usage("Проверьте адрес сервера.")
		}
		req.ContentLength = info.Size()
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Idempotency-Key", key)
		_, failure := c.send(req, &result, uploadError)
		if failure == nil && result.ID <= 0 {
			failure = invalidResponse()
		}
		if failure == nil {
			break
		}
		if failure.Code == "network" && attempt < c.uploadRetries && ctx.Err() == nil {
			continue
		}
		failure.Key = key
		return failure
	}
	result.Key = key
	if c.json {
		return json.NewEncoder(c.out).Encode(result)
	}
	_, err = fmt.Fprintf(c.out, "ID встречи: %d\nКлюч загрузки для --key: %s\n", result.ID, key)
	return err
}

func uploadError(resp *http.Response) *cliError {
	switch resp.StatusCode {
	case http.StatusConflict:
		return &cliError{Code: "key_conflict", Message: "С этим ключом уже загружена другая запись."}
	case http.StatusRequestEntityTooLarge:
		return &cliError{Code: "file_too_large", Message: "Размер записи превышает ограничение сервера."}
	case http.StatusBadRequest:
		return &cliError{Code: "invalid_upload", Message: "Проверьте запись и ключ загрузки."}
	default:
		return serverError(resp)
	}
}
