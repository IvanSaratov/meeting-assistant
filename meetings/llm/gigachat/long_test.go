package gigachat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
)

func chatAnswer(text string) *http.Response {
	return response(200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"`+text+`"}}]}`)
}

func TestLongTranscript(t *testing.T) {
	text := "Начало. " + strings.Repeat("Обсуждение. ", 3500) + "Середина. " + strings.Repeat("Обсуждение. ", 3500) + "Конец."
	summary := strings.Repeat("поручение ", 90) + "конец"
	for _, tc := range []struct {
		name   string
		failAt int
		want   error
	}{
		{"success", 0, nil},
		{"first part", 1, llm.ErrUnavailable},
		{"second part", 2, llm.ErrUnavailable},
		{"final summary", 3, llm.ErrUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var inputs []string
			logins := 0
			c := testClient(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.String() == tokenURL {
					logins++
					return response(200, token), nil
				}
				var body struct{ Messages []message }
				if r.URL.String() != chatURL || r.Header.Get("Authorization") != "Bearer test-token" ||
					json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 2 {
					t.Fatal("expected authorized chat request")
				}
				inputs = append(inputs, body.Messages[1].Content)
				if len(inputs) == tc.failAt {
					return response(503, "private"), nil
				}
				switch len(inputs) {
				case 1:
					return chatAnswer("решение А"), nil
				case 2:
					return chatAnswer("решение Б"), nil
				case 3:
					if !strings.Contains(body.Messages[0].Content, "до 180 слов") {
						t.Fatal("expected a larger word budget for the merged summary")
					}
					if !strings.Contains(body.Messages[0].Content, "Не переноси детали из одного поручения в другое") {
						t.Fatal("expected separate commitments in the final summary instruction")
					}
					return chatAnswer(summary), nil
				default:
					t.Fatal("unexpected request")
					return nil, nil
				}
			})
			got, err := c.Summarize(context.Background(), text)
			if !errors.Is(err, tc.want) || logins != 1 {
				t.Fatalf("err=%v, logins=%d", err, logins)
			}
			if tc.want != nil {
				if got != "" || len(inputs) != tc.failAt {
					t.Fatalf("got %q, chat requests %d", got, len(inputs))
				}
				return
			}
			if got != summary || len(inputs) != 3 || inputs[0]+inputs[1] != text || !strings.HasSuffix(inputs[0], ". ") ||
				inputs[2] != "решение А\n\nрешение Б" {
				t.Fatal("expected complete ordered parts and a single final summary")
			}
		})
	}
}

func TestLongTranscriptRejectsInvalidInput(t *testing.T) {
	c := testClient(t, func(*http.Request) (*http.Response, error) {
		t.Fatal("sent malformed transcript")
		return nil, nil
	})
	if got, err := c.Summarize(context.Background(), strings.Repeat("\x80", 150000)); got != "" || !errors.Is(err, llm.ErrInvalidRequest) {
		t.Fatal("expected invalid input error")
	}
}

func TestRejectsOversizedNotes(t *testing.T) {
	calls := 0
	c := testClient(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == tokenURL {
			return response(200, token), nil
		}
		calls++
		return chatAnswer(strings.Repeat("a", 60000)), nil
	})
	if got, err := c.Summarize(context.Background(), strings.Repeat("a", 300000)); got != "" || !errors.Is(err, llm.ErrInvalidRequest) || calls != 2 {
		t.Fatalf("summary bytes %d, err=%v, calls %d", len(got), err, calls)
	}
}

func TestTranscriptParts(t *testing.T) {
	for _, text := range []string{
		strings.Repeat("речь без пунктуации ", 50000),
		strings.Repeat("реплика\n", 10000),
		strings.Repeat("я", 80001),
		strings.Repeat("🌳", 40001),
		strings.Repeat("a", partBytes),
	} {
		parts := transcriptParts(text)
		if strings.Join(parts, "") != text {
			t.Fatal("lost part of the transcript")
		}
		for _, part := range parts {
			if len(part) == 0 || len(part) > partBytes || !utf8.ValidString(part) {
				t.Fatalf("invalid part of size %d", len(part))
			}
			if strings.Contains(text, " ") && !strings.HasSuffix(part, " ") {
				t.Fatal("split inside a word")
			}
			if strings.Contains(text, "\n") && !strings.HasSuffix(part, "\n") {
				t.Fatal("split inside a line")
			}
		}
		if len(text) == partBytes && len(parts) != 1 {
			t.Fatal("split a transcript at the exact limit")
		}
	}
}
