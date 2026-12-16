package meetings

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MeetingListItem содержит статус встречи и начало выжимки или расшифровки.
type MeetingListItem struct {
	MeetingStatus
	Description string
}

// List возвращает все встречи, начиная с последних загрузок.
func (s *RecordingService) List(ctx context.Context) ([]MeetingListItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	records, err := s.config.Metadata.List(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]MeetingListItem, len(records))
	for i, record := range records {
		description, err := s.description(ctx, record)
		if err != nil {
			return nil, fmt.Errorf("read description for meeting %d: %w", record.MeetingID, err)
		}
		items[i] = MeetingListItem{MeetingStatus: meetingStatus(record), Description: description}
	}
	return items, nil
}

func (s *RecordingService) description(ctx context.Context, record storage.StatusRecord) (string, error) {
	var key storage.FileKey
	switch {
	case MeetingState(record.Summary.State) == StateSummarized:
		key = record.Summary.ResultKey
	case MeetingState(record.Transcription.State) == StateTranscribed:
		key = record.Transcription.ResultKey
	default:
		return "", nil
	}
	file, err := s.config.Files.Open(ctx, key)
	if errors.Is(err, storage.ErrFileNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer file.Close()
	return descriptionLine(recordingReader{ctx, file}, s.config.DescriptionLength)
}

// Несколько пробелов и переносов подряд считаем за один пробел.
func descriptionLine(src io.Reader, limit int) (string, error) {
	reader := bufio.NewReaderSize(src, (min(limit, 1024)+1)*utf8.UTFMax)
	var text []rune
	space := false
	for len(text) <= limit {
		r, _, err := reader.ReadRune()
		if err == io.EOF {
			return string(text), nil
		}
		if err != nil {
			return "", err
		}
		if unicode.IsSpace(r) {
			space = len(text) > 0
			continue
		}
		if space {
			text = append(text, ' ')
			space = false
		}
		text = append(text, r)
	}
	return strings.TrimSpace(string(text[:limit-1])) + "…", nil
}
