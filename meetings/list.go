package meetings

import (
	"bufio"
	"context"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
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
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		description := record.Description
		if record.DescriptionLimit > s.config.DescriptionLength {
			description = shortenDescription([]rune(description), s.config.DescriptionLength)
		}
		items[i] = MeetingListItem{MeetingStatus: meetingStatus(record), Description: description}
	}
	return items, nil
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
	return shortenDescription(text, limit), nil
}

func shortenDescription(text []rune, limit int) string {
	if len(text) <= limit {
		return string(text)
	}
	return strings.TrimSpace(string(text[:limit-1])) + "…"
}
