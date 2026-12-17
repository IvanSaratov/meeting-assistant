package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/IvanSaratov/meeting-assistant/cmd/internal/api"
	"github.com/urfave/cli/v3"
)

func validMeeting(m api.Meeting) bool {
	return m.ID > 0 && m.State != "" && !m.CreatedAt.IsZero()
}

func (c *client) list(ctx context.Context, cmd *cli.Command) error {
	if cmd.NArg() != 0 {
		return usage("Использование — meetings list")
	}
	resp, err := c.request(ctx, "GET", "/meetings")
	if err != nil {
		return err
	}
	var items []api.Meeting
	if json.Unmarshal(resp.body, &items) != nil || items == nil {
		return invalidResponse
	}
	for _, item := range items {
		if !validMeeting(item) {
			return invalidResponse
		}
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(json.RawMessage(resp.body))
	}
	if len(items) == 0 {
		_, err = fmt.Fprintln(c.out, "Встреч пока нет.")
		return err
	}
	w := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tЗагружено\tСтатус\tОписание")
	for _, item := range items {
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\n", item.ID, item.CreatedAt.Local().Format(time.DateTime), item.State, item.Description)
	}
	return w.Flush()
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
	var m api.Meeting
	if json.Unmarshal(resp.body, &m) != nil || !validMeeting(m) || m.ID != id || m.Transcription.State == "" || m.Summary.State == "" {
		return invalidResponse
	}
	if c.json {
		return json.NewEncoder(c.out).Encode(json.RawMessage(resp.body))
	}
	var out strings.Builder
	fmt.Fprintf(&out, "ID встречи: %d\nЗагружено: %s\n", id, m.CreatedAt.Local().Format(time.DateTime))
	writeState := func(label string, op api.Operation) {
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
	writeState("Статус", m.Operation)
	writeState("Расшифровка", m.Transcription)
	writeState("Выжимка", m.Summary)
	if m.Message != "" {
		fmt.Fprintf(&out, "Последняя ошибка: %s\n", m.Message)
	}
	_, err = io.WriteString(c.out, out.String())
	return err
}
