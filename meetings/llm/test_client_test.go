package llm_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/testmeeting"
	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

func TestSummarize(t *testing.T) {
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithTimeout(ctx, -1)
	defer stop()
	const text = testmeeting.Transcript
	const summary = "Показ каталога заказчику в пятницу в 10:00. До четверга Ольга проверит цены, " +
		"Илья добавит фото. После показа отправим ссылку."
	for _, tc := range []struct {
		ctx         context.Context
		input, want string
		err         error
	}{
		{ctx, text, summary, nil},
		{ctx, "", "", llm.ErrUnknownTranscript},
		{ctx, strings.Replace(text, "пятницу", "субботу", 1), "", llm.ErrUnknownTranscript},
		{ctx, text + " ", "", llm.ErrUnknownTranscript},
		{expired, text, "", context.DeadlineExceeded},
		{canceled, text, "", context.Canceled},
		{canceled, "", "", context.Canceled},
	} {
		got, err := llm.TestClient{}.Summarize(tc.ctx, tc.input)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("Summarize(%q) returned %q, %v; want %q, %v", tc.input, got, err, tc.want, tc.err)
		}
	}
}
