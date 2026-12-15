package whispercpp_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/whispercpp"
)

func testClient(t *testing.T, script string) whispercpp.Client {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "whisper cli")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return whispercpp.Client{Binary: binary, Model: "local model.bin"}
}

func TestTranscribe(t *testing.T) {
	var client speech.Client = testClient(t, `
		test "$#" = 10
		test "$2" = "local model.bin"
		test "$*" = "-m local model.bin -l ru -f - -np -otxt -of -"
		test "$(cat)" = "recording"
		echo "diagnostic" >&2
		printf 'Первая строка.\nВторая строка.\n'
	`)
	input := iotest.DataErrReader(iotest.OneByteReader(strings.NewReader("recording")))
	text, err := client.Transcribe(context.Background(), input)
	if err != nil || text != "Первая строка.\nВторая строка." {
		t.Fatalf("got %q, %v; want the full transcript without diagnostics", text, err)
	}
}

func TestTranscribeFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		script string
		want   error
	}{
		{"invalid recording", "exit 11", speech.ErrInvalidAudio},
		{"model unavailable", "exit 3", speech.ErrUnavailable},
		{"empty transcript", "echo '  '", speech.ErrNoSpeech},
		{"recognition failed", "echo partial; exit 10", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testClient(t, "cat >/dev/null\n"+tc.script)
			text, err := client.Transcribe(context.Background(), strings.NewReader("audio"))
			if text != "" || err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %q, %v; want no text and error %v", text, err, tc.want)
			}
		})
	}
}

func TestTranscribeInvalidInput(t *testing.T) {
	client := testClient(t, "echo unexpected")
	if text, err := client.Transcribe(context.Background(), nil); text != "" || !errors.Is(err, speech.ErrInvalidAudio) {
		t.Fatalf("nil recording: got %q, %v; want invalid audio", text, err)
	}
	for _, invalid := range []whispercpp.Client{
		{Binary: client.Binary},
		{Model: client.Model},
		{Binary: filepath.Join(t.TempDir(), "absent"), Model: client.Model},
	} {
		text, err := invalid.Transcribe(context.Background(), strings.NewReader("audio"))
		if text != "" || !errors.Is(err, speech.ErrUnavailable) {
			t.Fatalf("got %q, %v; want unavailable", text, err)
		}
	}
}

func TestTranscribeReadError(t *testing.T) {
	for _, response := range []string{"echo partial", "exit 11"} {
		client := testClient(t, "cat >/dev/null; "+response)
		input := io.MultiReader(strings.NewReader("audio"), iotest.ErrReader(io.ErrUnexpectedEOF))
		text, err := client.Transcribe(context.Background(), input)
		if text != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("got %q, %v; want the read error without partial text", text, err)
		}
	}
}

func TestTranscribeCancellation(t *testing.T) {
	client := testClient(t, "echo partial; exec sleep 10")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if text, err := client.Transcribe(ctx, strings.NewReader("audio")); text != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %q, %v; want cancellation", text, err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	text, err := client.Transcribe(ctx, strings.NewReader("audio"))
	if text != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %q, %v; want timeout without partial text", text, err)
	}
}
