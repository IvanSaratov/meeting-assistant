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
	// Проверяем лимит без записи двухчасового WAV на диск в каждом тестовом прогоне.
	const wavBytes = 44 + 2*60*60*16000*2
	if limit := service.config.MaxBytes; limit < wavBytes || limit > 256<<20 {
		t.Fatalf("recording limit %d bytes, want room for a two-hour WAV within 256 MiB", limit)
	}
	if timeout := service.config.SpeechTimeout; timeout != 30*time.Minute {
		t.Fatalf("speech timeout %v, want 30 minutes", timeout)
	}
	if timeout := service.config.LLMTimeout; timeout != 2*time.Minute {
		t.Fatalf("LLM timeout %v, want 2 minutes", timeout)
	}
}
