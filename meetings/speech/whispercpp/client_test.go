package whispercpp_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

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

func TestTranscribeLanguage(t *testing.T) {
	client := testClient(t, `
		test "$3" = "-l"
		test "$4" = "en"
		cat >/dev/null
		echo "Meeting on Thursday."
	`)
	client.Language = "en"
	text, err := client.Transcribe(context.Background(), strings.NewReader("audio"))
	if err != nil || text != "Meeting on Thursday." {
		t.Fatalf("transcribe in English: got %q, %v", text, err)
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
