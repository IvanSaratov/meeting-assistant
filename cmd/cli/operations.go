package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
	"github.com/urfave/cli/v3"
)

func (c *client) readText(ctx context.Context, cmd *cli.Command) error {
	id, err := meetingID(cmd, 1)
	if err != nil {
		return err
	}
	path := "transcript"
	if cmd.Name == "summary" {
		path = "summary"
	}
	resp, err := c.request(ctx, "GET", fmt.Sprintf("/meetings/%d/%s", id, path))
	if err != nil {
		return err
	}
	if resp.mediaType != "text/plain" || len(resp.body) == 0 || !utf8.Valid(resp.body) {
		return invalidResponse
	}
	return c.printText(string(resp.body))
}

func (c *client) process(ctx context.Context, cmd *cli.Command) error {
	path := cmd.Name
	count := 1
	if cmd.Name == "retry" {
		op := cmd.Args().Get(1)
		if op != "transcribe" && op != "summarize" {
			return usage("Использование — meetings retry <id> <transcribe|summarize>")
		}
		path = op + "/retry"
		count = 2
	}
	id, err := meetingID(cmd, count)
	if err != nil {
		return err
	}
	resp, err := c.request(ctx, http.MethodPost, fmt.Sprintf("/meetings/%d/%s", id, path))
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
