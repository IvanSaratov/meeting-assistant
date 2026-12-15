package speech_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
)

func TestTranscribeControlFile(t *testing.T) {
	file, err := os.Open("testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var client speech.Client = speech.TestClient{}
	// Читаем по байту, последний приходит одновременно с EOF.
	input := iotest.DataErrReader(iotest.OneByteReader(file))
	got, err := client.Transcribe(context.Background(), input)
	const want = "В пятницу в десять утра показываем заказчику новый каталог.\n" +
		"До четверга Ольга проверит цены, а Илья добавит фотографии.\n" +
		"Ссылку на каталог отправим заказчику после показа."
	if err != nil || got != want {
		t.Fatalf("Transcribe returned %q, %v; want %q", got, err, want)
	}
}

func TestTranscribeErrors(t *testing.T) {
	data, err := os.ReadFile("testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(data)
	changed[0]++
	for _, tc := range []struct {
		name  string
		input io.Reader
		want  error
	}{
		{"nil", nil, speech.ErrUnknownRecording},
		{"empty", bytes.NewReader(nil), speech.ErrUnknownRecording},
		{"changed", bytes.NewReader(changed), speech.ErrUnknownRecording},
		{"truncated", bytes.NewReader(data[:len(data)-1]), speech.ErrUnknownRecording},
		{"extra byte", bytes.NewReader(append(data, 0)), speech.ErrUnknownRecording},
		{"read failure", io.MultiReader(bytes.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF)), io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := speech.TestClient{}
			got, err := client.Transcribe(context.Background(), tc.input)
			if got != "" || !errors.Is(err, tc.want) {
				t.Fatalf("got %q, %v; want no text and %v", got, err, tc.want)
			}
		})
	}
}

type cancelOnRead struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelOnRead) Read(p []byte) (int, error) {
	r.reads++
	r.cancel()
	return copy(p, "П"), nil
}

func TestTranscribeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input := &cancelOnRead{cancel: cancel}
	client := speech.TestClient{}
	for range 2 {
		got, err := client.Transcribe(ctx, input)
		if got != "" || !errors.Is(err, context.Canceled) || input.reads != 1 {
			t.Fatalf("got %q, %v and %d reads; want cancellation after the first read", got, err, input.reads)
		}
	}
}
