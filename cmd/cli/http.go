package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

var invalidResponse = &cliError{Code: "invalid_response", Message: "Сервер вернул некорректный ответ."}

func (c *client) request(ctx context.Context, method, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, nil)
	if err != nil {
		return nil, usage("Проверьте адрес сервера.")
	}
	return c.send(req)
}

func (c *client) send(req *http.Request) ([]byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if req.Header.Get("Idempotency-Key") != "" {
			switch resp.StatusCode {
			case http.StatusConflict:
				return nil, &cliError{Code: "key_conflict", Message: "С этим ключом уже загружена другая запись."}
			case http.StatusRequestEntityTooLarge:
				return nil, &cliError{Code: "file_too_large", Message: "Размер записи превышает ограничение сервера."}
			case http.StatusBadRequest:
				return nil, &cliError{Code: "invalid_upload", Message: "Проверьте запись и ключ загрузки."}
			}
		}
		return nil, &cliError{Code: "http_error", Message: fmt.Sprintf("Ошибка сервера HTTP %d.", resp.StatusCode)}
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, requestError(err)
	}
	return body, nil
}

func requestError(err error) *cliError {
	switch {
	case errors.Is(err, context.Canceled):
		return &cliError{Code: "canceled", Message: "Запрос отменён."}
	case errors.Is(err, context.DeadlineExceeded):
		return &cliError{Code: "timeout", Message: "Время ожидания ответа истекло."}
	default:
		return &cliError{Code: "network", Message: "Не удалось получить ответ сервера. Проверьте --url."}
	}
}
