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

func TestTranscribe(t *testing.T) {
	data, err := os.ReadFile("testdata/meeting.txt")
	if err != nil {
		t.Fatal(err)
	}
	const transcript = "В пятницу в десять утра показываем заказчику новый каталог.\n" +
		"До четверга Ольга проверит цены, а Илья добавит фотографии.\n" +
		"Ссылку на каталог отправим заказчику после показа."
	// Читаем по байту, последний приходит одновременно с EOF.
	control := iotest.DataErrReader(iotest.OneByteReader(bytes.NewReader(data)))
	broken := io.MultiReader(bytes.NewReader(data), iotest.ErrReader(io.ErrUnexpectedEOF))
	changed := bytes.Clone(data)
	changed[0]++
	var client speech.Client = speech.TestClient{}
	for _, tc := range []struct {
		name    string
		input   io.Reader
		want    string
		wantErr error
	}{
		{"control file", control, transcript, nil},
		{"nil", nil, "", speech.ErrUnknownRecording},
		{"empty", bytes.NewReader(nil), "", speech.ErrUnknownRecording},
		{"changed", bytes.NewReader(changed), "", speech.ErrUnknownRecording},
		{"truncated", bytes.NewReader(data[:len(data)-1]), "", speech.ErrUnknownRecording},
		{"extra byte", bytes.NewReader(append(data, 0)), "", speech.ErrUnknownRecording},
		{"read failure", broken, "", io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := client.Transcribe(t.Context(), tc.input)
			if got != tc.want || !errors.Is(err, tc.wantErr) {
				t.Fatalf("got %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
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
	ctx, cancel := context.WithCancel(t.Context())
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
