package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
)

type client struct {
	url           string
	json          bool
	uploadRetries int
	http          http.Client
	out           io.Writer
}

type cliError struct {
	Code    string `json:"error"`
	Message string `json:"message"`
	Key     string `json:"key,omitempty"`
}

func (e *cliError) Error() string { return e.Message }

func invalidResponse() *cliError {
	return &cliError{Code: "invalid_response", Message: "Сервер вернул некорректный ответ."}
}

type response struct {
	status int
	body   []byte
}

func (c *client) request(ctx context.Context, method, path string, dst any, extraStatus ...int) (*response, *cliError) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, nil)
	if err != nil {
		return nil, usage("Проверьте адрес сервера.")
	}
	return c.send(req, dst, serverError, extraStatus...)
}

func (c *client) send(req *http.Request, dst any, onError func(*http.Response) *cliError, extraStatus ...int) (*response, *cliError) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, requestError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && !slices.Contains(extraStatus, resp.StatusCode) {
		return nil, onError(resp)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, requestError(err)
	}
	if text, ok := dst.(*string); ok {
		mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if mediaType != "text/plain" || len(body) == 0 || !utf8.Valid(body) {
			return nil, invalidResponse()
		}
		*text = string(body)
	} else if json.Unmarshal(body, dst) != nil {
		return nil, invalidResponse()
	}
	return &response{status: resp.StatusCode, body: body}, nil
}

var serverMessages = map[string]string{
	"database_unavailable":    "База данных временно недоступна. Повторите позже.",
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
	var result api.Error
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
