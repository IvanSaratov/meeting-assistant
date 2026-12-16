package meetings

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

func TestSafeFailureReason(t *testing.T) {
	for _, tc := range []struct {
		op   worker.Operation
		err  error
		want string
	}{
		{worker.OperationTranscribe, speech.ErrInvalidAudio, "Формат аудио не поддерживается или файл повреждён"},
		{worker.OperationTranscribe, speech.ErrUnavailable, "Распознавание речи недоступно"},
		{worker.OperationTranscribe, speech.ErrNoSpeech, "В записи не удалось распознать речь"},
		{worker.OperationTranscribe, llm.ErrUnavailable, "Не удалось выполнить расшифровку"},
		{worker.OperationSummarize, errors.Join(context.DeadlineExceeded, llm.ErrUnavailable), "Истекло время ожидания ответа"},
		{worker.OperationSummarize, llm.ErrAccessDenied, "Нет доступа к языковой модели"},
		{worker.OperationSummarize, llm.ErrQuotaExceeded, "Исчерпан лимит токенов языковой модели"},
		{worker.OperationSummarize, llm.ErrRateLimited, "Слишком много запросов к языковой модели"},
		{worker.OperationSummarize, llm.ErrInvalidRequest, "Языковая модель отклонила запрос. Проверьте длину текста и настройки модели"},
		{worker.OperationSummarize, llm.ErrUnavailable, "Языковая модель недоступна"},
		{worker.OperationSummarize, llm.ErrInvalidResponse, "Языковая модель вернула некорректный ответ"},
	} {
		if got := safeFailureReason(tc.op, fmt.Errorf("token=secret: %w", tc.err)); got != tc.want {
			t.Errorf("%s, %v: got %q, want %q", tc.op, tc.err, got, tc.want)
		}
	}
}
