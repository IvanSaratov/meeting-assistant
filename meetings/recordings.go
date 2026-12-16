package meetings

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings/llm"
	"github.com/IvanSaratov/meeting-assistant/meetings/speech"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/worker"
)

var (
	ErrRecordingTooLarge = errors.New("recording exceeds the size limit")
	ErrRecordingEmpty    = errors.New("recording is empty")
)

// RecordingConfig определяет, где хранить записи и чем их обрабатывать.
type RecordingConfig struct {
	Files    storage.FileStore
	Metadata storage.MetadataStore
	Queue    worker.TaskQueue
	Speech   speech.Client
	LLM      llm.Client
	// SpeechTimeout включает чтение записи и распознавание. По умолчанию 30 минут.
	SpeechTimeout time.Duration
	// LLMTimeout ограничивает суммарное время чтения расшифровки и запросов к модели.
	// По умолчанию на всё отводится 2 минуты.
	LLMTimeout time.Duration
	// MaxBytes ограничивает размер оригинала. По умолчанию 256 МиБ.
	MaxBytes int64
	// DescriptionLength ограничивает описание в списке встреч, включая многоточие.
	// По умолчанию показываем до 160 символов.
	DescriptionLength int
	// В TempDir должно хватить места для всех одновременно загружаемых файлов.
	TempDir string
}

// RecordingService принимает записи и ставит в очередь задачи на расшифровку и выжимку.
type RecordingService struct {
	config RecordingConfig
}

// NewRecordingService требует Files и Metadata. Очередь нужна, если задан Speech или LLM.
func NewRecordingService(config RecordingConfig) (*RecordingService, error) {
	if config.Files == nil || config.Metadata == nil {
		return nil, errors.New("file and metadata stores are required")
	}
	if (config.Speech != nil || config.LLM != nil) && config.Queue == nil {
		return nil, errors.New("task queue is required when processing is enabled")
	}
	if config.MaxBytes < 0 {
		return nil, errors.New("recording size limit must be non-negative")
	}
	if config.DescriptionLength < 0 {
		return nil, errors.New("description length must be non-negative")
	}
	if config.DescriptionLength == 0 {
		config.DescriptionLength = 160
	}
	if config.SpeechTimeout < 0 {
		return nil, errors.New("speech timeout must be non-negative")
	}
	if config.LLMTimeout < 0 {
		return nil, errors.New("LLM timeout must be non-negative")
	}
	if config.MaxBytes == 0 {
		// Два часа PCM 16 кГц, 16 бит, моно занимают около 220 МиБ.
		config.MaxBytes = 256 << 20
	}
	if config.SpeechTimeout == 0 {
		config.SpeechTimeout = 30 * time.Minute
	}
	if config.LLMTimeout == 0 {
		config.LLMTimeout = 2 * time.Minute
	}
	return &RecordingService{config: config}, nil
}

// AcceptRecording сохраняет запись без запуска обработки. Повторная загрузка
// того же файла с тем же ключом вернёт прежний ID встречи.
func (s *RecordingService) AcceptRecording(ctx context.Context, deliveryKey string, src io.Reader) (int64, error) {
	if strings.TrimSpace(deliveryKey) == "" || src == nil {
		return 0, errors.New("delivery key and recording stream are required")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	file, err := os.CreateTemp(s.config.TempDir, "meeting-recording-*")
	if err != nil {
		return 0, fmt.Errorf("create temporary recording file: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	r := storage.RecordingRegistration{
		Key: sha256.Sum256([]byte(deliveryKey)),
	}
	r.Size, r.SHA256, err = copyRecording(ctx, src, file, s.config.MaxBytes)
	if err != nil {
		return 0, err
	}
	if r.Size == 0 {
		return 0, ErrRecordingEmpty
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return 0, err
	}
	if err := s.config.Files.Put(ctx, r.Key, file, r.Size, r.SHA256); err != nil {
		return 0, fmt.Errorf("save original recording: %w", err)
	}
	id, err := s.config.Metadata.Register(ctx, r)
	if err != nil {
		return 0, fmt.Errorf("register meeting: %w", err)
	}
	return id, nil
}

// OpenRecording открывает исходную запись. Поток закрывает вызывающий код.
func (s *RecordingService) OpenRecording(ctx context.Context, meetingID int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := s.config.Metadata.FileKey(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	return s.config.Files.Open(ctx, key)
}

func copyRecording(ctx context.Context, src io.Reader, dst io.Writer, limit int64) (int64, [sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	hash := sha256.New()
	reader := recordingReader{ctx, src}
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(reader, limit))
	if err != nil {
		return 0, digest, fmt.Errorf("copy recording: %w", err)
	}
	if size == limit {
		var extra [1]byte
		if _, err := io.ReadFull(reader, extra[:]); err == nil {
			return 0, digest, ErrRecordingTooLarge
		} else if err != io.EOF {
			return 0, digest, err
		}
	}
	hash.Sum(digest[:0])
	return size, digest, ctx.Err()
}

// Отмену проверяем между вызовами Read. Пока Read заблокирован,
// на отмену должен реагировать сам источник данных.
type recordingReader struct {
	ctx context.Context
	src io.Reader
}

func (r recordingReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}
