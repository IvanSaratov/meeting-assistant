package gigaam_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech/gigaam"
)

func testClient(t *testing.T, script string) gigaam.Client {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "gigaam transcribe")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nset -eu\n"+script+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return gigaam.Client{Binary: binary}
}

func TestTranscribe(t *testing.T) {
	var client speech.Client = testClient(t, `
		test "$#" = 1
		test "$1" = "-"
		test "$(cat)" = "recording"
		echo diagnostic >&2
		echo 'Созвон в четверг в 14:30.'
	`)
	input := iotest.DataErrReader(iotest.OneByteReader(strings.NewReader("recording")))
	got, err := client.Transcribe(context.Background(), input)
	if err != nil || got != "Созвон в четверг в 14:30." {
		t.Fatalf("got %q, %v; want the transcript with punctuation", got, err)
	}
}

func TestTranscribeOptions(t *testing.T) {
	client := testClient(t, `
		cat >/dev/null
		printf '%s\n' "$@"
	`)
	for _, tc := range []struct {
		model, device, cacheDir string
		want                    string
	}{
		{"v4_rnnt", "auto", "", "-"},
		{"", "cpu", "", "-\ncpu"},
		{"v4_ctc", "", "", "-\nauto\nv4_ctc"},
		{"", "mps", "local cache", "-\nmps\nv4_rnnt\nlocal cache"},
	} {
		client.Model, client.Device, client.CacheDir = tc.model, tc.device, tc.cacheDir
		got, err := client.Transcribe(context.Background(), strings.NewReader("audio"))
		if err != nil || got != tc.want {
			t.Errorf("got arguments %q, %v; want %q", got, err, tc.want)
		}
	}
}

func TestInvalidOptions(t *testing.T) {
	for _, tc := range []struct {
		client gigaam.Client
		want   error
	}{
		{gigaam.Client{Model: "models/v4_rnnt"}, gigaam.ErrInvalidModel},
		{gigaam.Client{Model: "local.ckpt"}, gigaam.ErrInvalidModel},
		{gigaam.Client{Device: "unknown"}, gigaam.ErrInvalidDevice},
	} {
		if err := tc.client.Validate(); !errors.Is(err, tc.want) {
			t.Errorf("got %v, want %v", err, tc.want)
		}
	}
}

func TestMissingEnvironment(t *testing.T) {
	script, err := os.ReadFile("transcribe")
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), "transcribe")
	if err := os.WriteFile(binary, script, 0700); err != nil {
		t.Fatal(err)
	}
	client := gigaam.Client{Binary: binary}
	got, err := client.Transcribe(context.Background(), strings.NewReader("audio"))
	if got != "" || !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("got %q, %v; want unavailable", got, err)
	}
}
