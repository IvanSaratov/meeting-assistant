package meetings

import (
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

func TestDefaultRecordingLimits(t *testing.T) {
	service, err := NewRecordingService(RecordingConfig{
		Files:    struct{ storage.FileStore }{},
		Metadata: struct{ storage.MetadataStore }{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if limit := service.config.MaxBytes; limit != 256<<20 {
		t.Fatalf("recording limit %d bytes, want 256 MiB", limit)
	}
	if timeout := service.config.SpeechTimeout; timeout != 30*time.Minute {
		t.Fatalf("speech timeout %v, want 30 minutes", timeout)
	}
	if timeout := service.config.LLMTimeout; timeout != 2*time.Minute {
		t.Fatalf("LLM timeout %v, want 2 minutes", timeout)
	}
}
