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
		{MeetingID: 3, CreatedAt: created, Transcription: transcript, Summary: summary},
		{MeetingID: 2, CreatedAt: created, Transcription: transcript, Summary: failed},
		{MeetingID: 1, CreatedAt: created, Transcription: storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{3}}},
	}
	prefix := strings.Repeat("я", 158) + "📅"
	files := memoryFiles{
		transcript.ResultKey: []byte(prefix + "ещё текст"),
		summary.ResultKey:    []byte(strings.Repeat(" ", 1000) + "Обсудили\n\tплан.  "),
	}
	service := recordingService(t, meetings.RecordingConfig{Metadata: listMetadata{records: records}, Files: files})
	got, err := service.List(context.Background())
	if err != nil || len(got) != len(records) {
		t.Fatalf("List returned %d meetings, %v", len(got), err)
	}
	states := []meetings.MeetingState{meetings.StateUploaded, meetings.StateCompleted, meetings.StateFailed, meetings.StateTranscribed}
	descriptions := []string{"", "Обсудили план.", prefix + "…", ""}
	for i, item := range got {
		if item.MeetingID != records[i].MeetingID || item.CreatedAt != created || item.State != states[i] || item.Description != descriptions[i] {
			t.Errorf("meeting %d: got %+v; want state %s, description %q", records[i].MeetingID, item, states[i], descriptions[i])
		}
	}
	if got[2].ErrorMessage != failed.ErrorMessage || got[2].Transcription.State != meetings.StateTranscribed {
		t.Errorf("summary failure lost operation status: %+v", got[2])
	}
}

type listFile struct {
	storage.FileStore
	*strings.Reader
	opened []storage.FileKey
	closed bool
}

func (f *listFile) Open(_ context.Context, key storage.FileKey) (io.ReadCloser, error) {
	f.opened = append(f.opened, key)
	return f, nil
}

func (f *listFile) Close() error {
	f.closed = true
	return nil
}

func TestListReadsOnlySummaryPrefix(t *testing.T) {
	record := storage.StatusRecord{
		MeetingID:     42,
		Transcription: storage.OperationRecord{State: "transcribed", ResultKey: storage.FileKey{1}},
		Summary:       storage.OperationRecord{State: "summarized", ResultKey: storage.FileKey{2}},
	}
	files := &listFile{Reader: strings.NewReader(strings.Repeat("📅", 10000))}
	service := recordingService(t, meetings.RecordingConfig{
		Metadata: listMetadata{records: []storage.StatusRecord{record}}, Files: files, DescriptionLength: 12,
	})
	got, err := service.List(context.Background())
	if err != nil || len(got) != 1 || got[0].Description != strings.Repeat("📅", 11)+"…" {
		t.Fatalf("got %+v, %v; want a shortened summary", got, err)
	}
	if len(files.opened) != 1 || files.opened[0] != record.Summary.ResultKey || !files.closed {
		t.Fatalf("opened %v, closed %t; want only the summary opened and closed", files.opened, files.closed)
	}
	if n := files.Size() - int64(files.Len()); n > 52 {
		t.Errorf("read %d bytes for a description, want at most 52", n)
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
	records := []storage.StatusRecord{{MeetingID: 2}, {MeetingID: 1, Transcription: storage.OperationRecord{State: "transcribed"}}}
	for _, tc := range []struct {
		ctx      context.Context
		metadata listMetadata
		want     error
	}{
		{canceled, listMetadata{}, context.Canceled},
		{ctx, listMetadata{err: dbErr}, dbErr},
		{ctx, listMetadata{records: records}, io.ErrUnexpectedEOF},
	} {
		service := recordingService(t, meetings.RecordingConfig{Metadata: tc.metadata, Files: interruptedResult{}})
		if got, err := service.List(tc.ctx); !errors.Is(err, tc.want) || len(got) != 0 {
			t.Errorf("got %+v, %v; want no partial list and %v", got, err, tc.want)
		}
	}
}
