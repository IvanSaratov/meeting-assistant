package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/urfave/cli/v3"
)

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
		TaskID int64  `json:"task_id"`
		Text   string `json:"text"`
	}
	if json.Unmarshal(resp.body, &result) != nil {
		return invalidResponse
	}
	if resp.status == http.StatusAccepted {
		if result.TaskID <= 0 || result.Text != "" {
			return invalidResponse
		}
		if c.json {
			return json.NewEncoder(c.out).Encode(map[string]int64{"task_id": result.TaskID})
		}
		_, err = fmt.Fprintf(c.out, "ID задачи: %d\nПроверить состояние: meetings status %d\n", result.TaskID, id)
		return err
	}
	if result.Text == "" || result.TaskID != 0 {
		return invalidResponse
	}
	return c.printText(result.Text)
}
