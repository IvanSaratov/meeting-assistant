package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
)

var invalidResponse = &cliError{Code: "invalid_response", Message: "Сервер вернул некорректный ответ."}

type response struct {
	status    int
	body      []byte
	mediaType string
}

func (c *client) request(ctx context.Context, method, path string) (*response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, nil)
	if err != nil {
		return nil, usage("Проверьте адрес сервера.")
	}
	return c.send(req)
}

func (c *client) send(req *http.Request) (*response, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	accepted := resp.StatusCode == http.StatusAccepted && req.Method == http.MethodPost && req.Body == nil
	if resp.StatusCode != http.StatusOK && !accepted {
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
		return nil, serverError(resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, requestError(err)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return &response{status: resp.StatusCode, body: body, mediaType: mediaType}, nil
}

var serverMessages = map[string]string{
	"meeting_not_found":       "Встреча с этим ID не найдена.",
	"result_not_ready":        "Результат ещё не готов. Проверьте статус встречи.",
	"task_failed":             "Обработка завершилась ошибкой. Узнайте причину через status и повторите операцию через retry.",
	"transcription_not_ready": "Сначала дождитесь готовности расшифровки.",
	"task_not_started":        "Операция ещё не запускалась.",
	"provider_disabled":       "На сервере отключён обработчик этой операции.",
	"file_unavailable":        "Файл встречи недоступен.",
	"internal_error":          "Внутренняя ошибка сервера.",
}

func serverError(resp *http.Response) *cliError {
	var result struct {
		Code string `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) == nil {
		if message, ok := serverMessages[result.Code]; ok {
			return &cliError{Code: result.Code, Message: message}
		}
	}
	return &cliError{Code: "http_error", Message: fmt.Sprintf("Ошибка сервера HTTP %d.", resp.StatusCode)}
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
