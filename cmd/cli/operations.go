package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
)

func (c *client) readText(ctx context.Context, _ int64, path string) error {
	resp, err := c.request(ctx, "GET", path)
	if err != nil {
		return err
	}
	if resp.mediaType != "text/plain" || len(resp.body) == 0 || !utf8.Valid(resp.body) {
		return invalidResponse
	}
	return c.printText(string(resp.body))
}

func (c *client) process(ctx context.Context, id int64, path string) error {
	resp, err := c.request(ctx, http.MethodPost, path)
	if err != nil {
		return err
	}
	var result struct {
		api.Task
		api.TextResult
	}
	if json.Unmarshal(resp.body, &result) != nil {
		return invalidResponse
	}
	if resp.status == http.StatusAccepted {
		if result.TaskID <= 0 || result.Text != "" {
			return invalidResponse
		}
		if c.json {
			return json.NewEncoder(c.out).Encode(result.Task)
		}
		_, err = fmt.Fprintf(c.out, "ID задачи: %d\nПроверить состояние: meetings status %d\n", result.TaskID, id)
		return err
	}
	if result.Text == "" || result.TaskID != 0 {
		return invalidResponse
	}
	return c.printText(result.Text)
}

func (c *client) printText(text string) error {
	if c.json {
		return json.NewEncoder(c.out).Encode(api.TextResult{Text: text})
	}
	_, err := io.WriteString(c.out, text)
	return err
}
