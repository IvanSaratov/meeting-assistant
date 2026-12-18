package meetings_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

type listMetadata struct {
	storage.MetadataStore
	records []storage.StatusRecord
	err     error
}

func (m listMetadata) List(context.Context) ([]storage.StatusRecord, error) {
	return m.records, m.err
}

func TestList(t *testing.T) {
	created := time.Unix(1000, 0).UTC()
	transcript := storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{1}}
	summary := storage.OperationRecord{State: "summarized", ResultKey: storage.FileKey{2}}
	failed := storage.OperationRecord{State: "failed", ErrorMessage: "timeout"}
	records := []storage.StatusRecord{
		{MeetingID: 4, CreatedAt: created},
		{MeetingID: 3, CreatedAt: created, Transcription: transcript, Summary: summary, Description: "Обсудили план.", DescriptionLimit: 160},
		{MeetingID: 2, CreatedAt: created, Transcription: transcript, Summary: failed, Description: "Запись встречи…", DescriptionLimit: 15},
		{MeetingID: 1, CreatedAt: created, Transcription: storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{3}}},
	}
	files := &listFile{Reader: strings.NewReader("")}
	service := recordingService(t, meetings.RecordingConfig{Metadata: listMetadata{records: records}, Files: files})
	got, err := service.List(context.Background())
	if err != nil || len(got) != len(records) {
		t.Fatalf("List returned %d meetings, %v", len(got), err)
	}
	states := []meetings.MeetingState{meetings.StateUploaded, meetings.StateCompleted, meetings.StateFailed, meetings.StateTranscribed}
	descriptions := []string{"", "Обсудили план.", "Запись встречи…", ""}
	for i, item := range got {
		if item.MeetingID != records[i].MeetingID || item.CreatedAt != created || item.State != states[i] || item.Description != descriptions[i] {
			t.Errorf("meeting %d: got %+v; want state %s, description %q", records[i].MeetingID, item, states[i], descriptions[i])
		}
	}
	if got[2].ErrorMessage != failed.ErrorMessage || got[2].Transcription.State != meetings.StateTranscribed {
		t.Errorf("summary failure lost operation status: %+v", got[2])
	}
	if files.opened {
		t.Error("list opened a result file")
	}
}

type listFile struct {
	storage.FileStore
	*strings.Reader
	opened bool
	closed bool
}

func (f *listFile) Open(context.Context, storage.FileKey) (io.ReadCloser, error) {
	f.opened = true
	return f, nil
}

func (f *listFile) Close() error {
	f.closed = true
	return nil
}

func TestListWithShorterDescriptionLimit(t *testing.T) {
	records := []storage.StatusRecord{
		{MeetingID: 42, Description: "Итоги 📅 встречи", DescriptionLimit: 160},
		{MeetingID: 41, Description: "План", DescriptionLimit: 160},
	}
	service := recordingService(t, meetings.RecordingConfig{
		Metadata: listMetadata{records: records}, Files: memoryFiles{}, DescriptionLength: 8,
	})
	got, err := service.List(t.Context())
	if err != nil || len(got) != 2 || got[0].Description != "Итоги 📅…" || got[1].Description != "План" {
		t.Fatalf("unexpected descriptions: %+v, %v", got, err)
	}
}

func TestListEmpty(t *testing.T) {
	service := recordingService(t, meetings.RecordingConfig{Metadata: listMetadata{}, Files: memoryFiles{}})
	if got, err := service.List(context.Background()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("got %#v, %v; want empty list", got, err)
	}
}

func TestListErrors(t *testing.T) {
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	dbErr := errors.New("list failed")
	for _, tc := range []struct {
		ctx      context.Context
		metadata listMetadata
		want     error
	}{
		{canceled, listMetadata{}, context.Canceled},
		{ctx, listMetadata{err: dbErr}, dbErr},
	} {
		service := recordingService(t, meetings.RecordingConfig{Metadata: tc.metadata, Files: memoryFiles{}})
		if got, err := service.List(tc.ctx); !errors.Is(err, tc.want) || len(got) != 0 {
			t.Errorf("got %+v, %v; want no partial list and %v", got, err, tc.want)
		}
	}
}
