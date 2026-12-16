package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/urfave/cli/v3"
)

type operation struct {
	TaskID    int64      `json:"task_id"`
	State     string     `json:"state"`
	ChangedAt *time.Time `json:"state_changed_at"`
	Message   string     `json:"error_message"`
}

func meetingID(cmd *cli.Command, count int) (int64, error) {
	id, err := strconv.ParseInt(cmd.Args().First(), 10, 64)
	if cmd.NArg() != count || err != nil || id <= 0 {
		return 0, usage("Использование — meetings " + cmd.Name + " " + cmd.ArgsUsage + ". ID должен быть положительным целым числом.")
	}
	return id, nil
}

func (c *client) status(ctx context.Context, cmd *cli.Command) error {
	id, err := meetingID(cmd, 1)
	if err != nil {
		return err
	}
	resp, err := c.request(ctx, "GET", fmt.Sprintf("/meetings/%d/status", id))
	if err != nil {
		return err
	}
	var m meeting
	if json.Unmarshal(resp.body, &m) != nil || m.ID != id || m.CreatedAt.IsZero() || m.State == "" || m.Transcription.State == "" || m.Summary.State == "" {
		return invalidResponse
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(json.RawMessage(resp.body))
	}
	var out strings.Builder
	fmt.Fprintf(&out, "ID встречи: %d\nЗагружено: %s\n", id, m.CreatedAt.Local().Format(time.DateTime))
	writeState := func(label string, op operation) {
		fmt.Fprintf(&out, "%s: %s", label, op.State)
		if op.TaskID != 0 {
			fmt.Fprintf(&out, " · Задача №%d", op.TaskID)
		}
		if op.ChangedAt != nil {
			fmt.Fprintf(&out, " (%s)", op.ChangedAt.Local().Format(time.DateTime))
		}
		out.WriteByte('\n')
		if op.Message != "" && op.Message != m.Message {
			fmt.Fprintf(&out, "Ошибка: %s\n", op.Message)
		}
	}
	writeState("Статус", m.operation)
	writeState("Расшифровка", m.Transcription)
	writeState("Выжимка", m.Summary)
	if m.Message != "" {
		fmt.Fprintf(&out, "Последняя ошибка: %s\n", m.Message)
	}
	_, err = io.WriteString(c.out, out.String())
	return err
}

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

func (c *client) printText(text string) error {
	if c.json {
		return json.NewEncoder(c.out).Encode(map[string]string{"text": text})
	}
	_, err := io.WriteString(c.out, text)
	return err
}
