package cli_test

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
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/internal/cli"
)

func testBinary(t *testing.T, script string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "speech cli")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return binary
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
			binary := testBinary(t, "cat >/dev/null\n"+tc.script)
			text, err := cli.Transcribe(context.Background(), strings.NewReader("audio"), binary)
			if text != "" || err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("got %q, %v; want no text and error %v", text, err, tc.want)
			}
		})
	}
}

func TestTranscribeReadError(t *testing.T) {
	for _, response := range []string{"echo partial", "exit 11"} {
		binary := testBinary(t, "cat >/dev/null; "+response)
		input := io.MultiReader(strings.NewReader("audio"), iotest.ErrReader(io.ErrUnexpectedEOF))
		text, err := cli.Transcribe(context.Background(), input, binary)
		if text != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("got %q, %v; want the read error without partial text", text, err)
		}
	}
}

func TestTranscribeRejectsEarlyExit(t *testing.T) {
	binary := testBinary(t, "head -c 1 >/dev/null; echo partial")
	input := strings.NewReader(strings.Repeat("a", 1<<20))
	text, err := cli.Transcribe(context.Background(), input, binary)
	if text != "" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("got %q, %v; want unexpected EOF without partial text", text, err)
	}
}

func TestCancellation(t *testing.T) {
	// sleep играет роль FFmpeg. При отмене он должен завершиться вместе с клиентом.
	binary := testBinary(t, "echo partial; sleep 3 & wait")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if text, err := cli.Transcribe(ctx, strings.NewReader("audio"), binary); text != "" || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %q, %v; want cancellation", text, err)
	}

	ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	text, err := cli.Transcribe(ctx, strings.NewReader("audio"), binary)
	if text != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %q, %v; want timeout without partial text", text, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("cancellation waited for the child process to finish")
	}
}
