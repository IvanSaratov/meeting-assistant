package main

import (
	"context"
	"encoding/json"
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/urfave/cli/v3"
)

type meeting struct {
	ID int64 `json:"meeting_id"`
	operation
	Transcription operation `json:"transcription"`
	Summary       operation `json:"summary"`
	CreatedAt     time.Time `json:"created_at"`
	Description   string    `json:"description"`
}

func (m meeting) valid() bool {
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
	var items []meeting
	if json.Unmarshal(resp.body, &items) != nil || items == nil {
		return invalidResponse
	}
	for _, item := range items {
		if !item.valid() {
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
