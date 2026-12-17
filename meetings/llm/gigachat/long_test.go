package gigachat

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

func TestLongTranscript(t *testing.T) {
	discussion := strings.Repeat("Обсуждение. ", 3500)
	first := discussion + "Решение А. "
	second := "Перейдём к следующему вопросу. " + discussion + "Решение Б."
	summary := strings.Repeat("поручение ", 90) + "конец"
	for _, tc := range []struct {
		name   string
		failAt int
	}{
		{"success", 0},
		{"first part", 1},
		{"second part", 2},
		{"final summary", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := []chatStep{
				{notesPrompt, first, chatAnswer("решение А")},
				{notesPrompt, second, chatAnswer("решение Б")},
				{mergePrompt, "решение А\n\nрешение Б", chatAnswer(summary)},
			}
			want := summary
			var wantErr error
			if tc.failAt > 0 {
				steps = steps[:tc.failAt]
				steps[tc.failAt-1].reply = response(503, "private")
				want, wantErr = "", llm.ErrUnavailable
			}
			got, err := runChat(t, Config{}, first+second, steps...)
			if got != want || !errors.Is(err, wantErr) {
				t.Fatalf("got %q, %v; want %q, %v", got, err, want, wantErr)
			}
		})
	}
}

func TestRetryRejectedTranscriptPart(t *testing.T) {
	first := strings.Repeat("a", 1024)
	second := strings.Repeat("b", 1024)
	got, err := runChat(t, Config{PartBytes: 1024}, first+second,
		chatStep{notesPrompt, first, chatAnswer("А")},
		chatStep{notesPrompt, second, response(401, "private")},
		chatStep{notesPrompt, second, chatAnswer("Б")},
		chatStep{mergePrompt, "А\n\nБ", chatAnswer("Итог")},
	)
	if err != nil || got != "Итог" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestConfiguredTranscriptLimit(t *testing.T) {
	cfg := Config{Scope: "GIGACHAT_API_B2B", Temperature: 0.3, PartBytes: 1024}
	// Середина текста попадает внутрь четырёхбайтового символа.
	first := strings.Repeat("🌳", 128)
	second := first + "🌳"
	got, err := runChat(t, cfg, first+second,
		chatStep{notesPrompt, first, chatAnswer("А")},
		chatStep{notesPrompt, second, chatAnswer("Б")},
		chatStep{mergePrompt, "А\n\nБ", chatAnswer("Итог")},
	)
	if got != "Итог" || err != nil {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestLongTranscriptRejectsInvalidInput(t *testing.T) {
	c := testClient(t, Config{}, func(*http.Request) (*http.Response, error) {
		t.Fatal("sent malformed transcript")
		return nil, nil
	})
	if got, err := c.Summarize(t.Context(), strings.Repeat("\x80", 150000)); got != "" || !errors.Is(err, llm.ErrInvalidRequest) {
		t.Fatal("expected invalid input error")
	}
}

func TestRejectsOversizedNotes(t *testing.T) {
	cfg := Config{Scope: "GIGACHAT_API_CORP", Temperature: 2, PartBytes: 2048}
	part := strings.Repeat("a", cfg.PartBytes)
	notes := strings.Repeat("b", cfg.PartBytes/2)
	got, err := runChat(t, cfg, strings.Repeat(part, 4),
		chatStep{notesPrompt, part, chatAnswer(notes)},
		chatStep{notesPrompt, part, chatAnswer(notes)},
	)
	if got != "" || !errors.Is(err, llm.ErrInvalidRequest) {
		t.Fatalf("summary bytes %d, err=%v", len(got), err)
	}
}

func TestTranscriptParts(t *testing.T) {
	for _, tc := range []struct{ text, suffix string }{
		{strings.Repeat("речь без пунктуации ", 50000), " "},
		{strings.Repeat("реплика\n", 10000), "\n"},
		{strings.Repeat("я", 80001), ""},
		{strings.Repeat("🌳", 40001), ""},
		{strings.Repeat("a", defaultPartBytes), ""},
	} {
		parts := slices.Collect(transcriptParts(tc.text, defaultPartBytes))
		if strings.Join(parts, "") != tc.text {
			t.Fatal("lost part of the transcript")
		}
		if len(tc.text) == defaultPartBytes && len(parts) != 1 {
			t.Fatal("split a transcript at the exact limit")
		}
		for _, part := range parts {
			if len(part) == 0 || len(part) > defaultPartBytes || !utf8.ValidString(part) {
				t.Fatalf("invalid part of size %d", len(part))
			}
			if !strings.HasSuffix(part, tc.suffix) {
				t.Fatalf("expected a split after %q", tc.suffix)
			}
		}
	}
}

func BenchmarkTranscriptParts(b *testing.B) {
	const sentence = "Мы обсудили план. "
	text := strings.Repeat(sentence, (1<<20)/len(sentence))
	for _, tc := range []struct {
		name, text string
		firstOnly  bool
	}{
		{"160KiB", text[:160<<10], false},
		{"1MiB", text, false},
		{"1MiB/first", text, true},
		{"1MiB/no-punctuation", strings.Repeat("план дня ", 1<<16), false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				size := 0
				for part := range transcriptParts(tc.text, defaultPartBytes) {
					size += len(part)
					if tc.firstOnly {
						break
					}
				}
				if size == 0 {
					b.Fatal("no transcript parts")
				}
			}
		})
	}
}
