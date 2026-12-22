package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
)

func (c *client) readText(ctx context.Context, _ int64, path string) error {
	var text []byte
	if _, failure := c.request(ctx, "GET", path, &text); failure != nil {
		return failure
	}
	if c.json {
		return c.printText(string(text))
	}
	_, err := c.out.Write(text)
	return err
}

func (c *client) process(ctx context.Context, id int64, path string) error {
	var result struct {
		api.Task
		api.TextResult
	}
	resp, failure := c.request(ctx, http.MethodPost, path, &result, http.StatusAccepted)
	if failure != nil {
		return failure
	}
	switch {
	case resp.status == http.StatusOK && result.Text != "" && result.TaskID == 0:
		return c.printText(result.Text)
	case resp.status == http.StatusAccepted && result.TaskID > 0 && result.Text == "":
		if c.json {
			return json.NewEncoder(c.out).Encode(result.Task)
		}
		_, err := fmt.Fprintf(c.out, "ID задачи: %d\nПроверить состояние: meetings status %d\n", result.TaskID, id)
		return err
	default:
		return invalidResponse()
	}
}

func (c *client) printText(text string) error {
	if c.json {
		return json.NewEncoder(c.out).Encode(api.TextResult{Text: text})
	}
	_, err := io.WriteString(c.out, text)
	return err
}
