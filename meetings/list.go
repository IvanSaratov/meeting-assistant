package meetings

import (
	"context"
	"strings"
	"unicode"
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
func descriptionLine(ctx context.Context, text string, limit int) (string, error) {
	var line []rune
	space := false
	for _, r := range text {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if unicode.IsSpace(r) {
			space = len(line) > 0
			continue
		}
		if space {
			line = append(line, ' ')
			space = false
		}
		line = append(line, r)
		if len(line) > limit {
			break
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return shortenDescription(line, limit), nil
}

func shortenDescription(text []rune, limit int) string {
	if len(text) <= limit {
		return string(text)
	}
	return strings.TrimSpace(string(text[:limit-1])) + "…"
}
