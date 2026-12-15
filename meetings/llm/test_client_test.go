package llm_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
)

func controlTranscript(t *testing.T) string {
	t.Helper()
	file, err := os.Open("../speech/testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	text, err := speech.TestClient{}.Transcribe(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func TestSummarizeControlTranscript(t *testing.T) {
	var client llm.Client = llm.TestClient{}
	got, err := client.Summarize(context.Background(), controlTranscript(t))
	const want = "Показ каталога заказчику в пятницу в 10:00. До четверга Ольга проверит цены, " +
		"Илья добавит фото. После показа отправим ссылку."
	if err != nil || got != want {
		t.Fatalf("Summarize returned %q, %v; want %q", got, err, want)
	}
}

func TestSummarizeErrors(t *testing.T) {
	text := controlTranscript(t)
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithTimeout(ctx, -time.Second)
	defer stop()

	client := llm.TestClient{}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		text string
		want error
	}{
		{"empty", ctx, "", llm.ErrUnknownTranscript},
		{"changed date", ctx, strings.Replace(text, "пятницу", "субботу", 1), llm.ErrUnknownTranscript},
		{"truncated", ctx, strings.TrimSuffix(text, "."), llm.ErrUnknownTranscript},
		{"extra text", ctx, text + " Показ отменили.", llm.ErrUnknownTranscript},
		{"canceled", canceled, text, context.Canceled},
		{"canceled before validation", canceled, "", context.Canceled},
		{"expired", expired, text, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := client.Summarize(tc.ctx, tc.text)
			if got != "" || !errors.Is(err, tc.want) {
				t.Fatalf("got %q, %v; want no summary and %v", got, err, tc.want)
			}
		})
	}
}
