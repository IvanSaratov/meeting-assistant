package meetings

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/audio"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

var (
	ErrRecordingTooLarge = errors.New("recording exceeds the size limit")
	ErrUnsupportedFormat = audio.ErrUnsupported
)

// RecordingConfig задаёт хранилища файлов и метаданных для приёма встреч.
// При замене Files перенесите оригиналы с сохранением ключей или подключите пустые Files и Metadata.
type RecordingConfig struct {
	Files    storage.FileStore
	Metadata storage.MetadataStore
	// MaxBytes ограничивает размер одного оригинала. Нулевое значение выбирает 5 МиБ.
	MaxBytes int64
	// TempDir задаёт каталог для подготовки входного потока. По умолчанию используется системный.
	TempDir string
}

// RecordingService управляет записями встреч и профилями владельцев.
type RecordingService struct {
	profiles Service
	config   RecordingConfig
}

// NewRecordingService создаёт сервис для работы с профилями и готовыми записями.
func NewRecordingService(users UserStore, config RecordingConfig) (*RecordingService, error) {
	if users == nil || config.Files == nil || config.Metadata == nil {
		return nil, errors.New("user, file, and metadata stores are required")
	}
	if config.MaxBytes < 0 {
		return nil, errors.New("recording size limit must be non-negative")
	}
	if config.MaxBytes == 0 {
		config.MaxBytes = 5 << 20
	}
	return &RecordingService{profiles: Service{users: users}, config: config}, nil
}

// GetOrCreateUser находит профиль владельца или создаёт его при первом обращении.
func (s *RecordingService) GetOrCreateUser(ctx context.Context, identity Identity) (User, error) {
	return s.profiles.GetOrCreateUser(ctx, identity)
}

// AcceptRecording сохраняет оригинал и регистрирует встречу с задачей обработки.
// Клиент повторяет ту же отправку с тем же ключом и полным содержимым файла.
func (s *RecordingService) AcceptRecording(ctx context.Context, owner Identity, deliveryKey string, src io.Reader) (int64, error) {
	if strings.TrimSpace(deliveryKey) == "" || src == nil {
		return 0, errors.New("delivery key and recording stream are required")
	}
	user, err := s.GetOrCreateUser(ctx, owner)
	if err != nil {
		return 0, err
	}
	file, err := os.CreateTemp(s.config.TempDir, "meeting-recording-*")
	if err != nil {
		return 0, fmt.Errorf("create temporary recording file: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	r := storage.RecordingRegistration{
		OwnerID: user.ID, DeliveryKey: deliveryKey, Key: fileKey(owner, deliveryKey),
	}
	r.Size, r.SHA256, err = copyRecording(ctx, src, file, s.config.MaxBytes)
	if err != nil {
		return 0, err
	}
	r.Format, err = audio.Detect(file, r.Size)
	if errors.Is(err, ErrUnsupportedFormat) {
		// Ключ мог занять корректный оригинал ещё до сбоя регистрации встречи.
		original, openErr := s.config.Files.Open(ctx, r.Key)
		switch {
		case openErr == nil:
			original.Close()
			return 0, storage.ErrFileConflict
		case !errors.Is(openErr, storage.ErrFileNotFound):
			return 0, errors.Join(err, openErr)
		}
	}
	if err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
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

// OpenRecording открывает оригинал встречи владельца. Поток закрывает вызывающий код.
func (s *RecordingService) OpenRecording(ctx context.Context, owner Identity, meetingID int64) (io.ReadCloser, error) {
	user, err := s.GetOrCreateUser(ctx, owner)
	if err != nil {
		return nil, err
	}
	key, err := s.config.Metadata.FileKey(ctx, user.ID, meetingID)
	if err != nil {
		return nil, err
	}
	return s.config.Files.Open(ctx, key)
}

func fileKey(owner Identity, deliveryKey string) storage.FileKey {
	hash := sha256.New()
	for _, field := range []string{owner.Source, owner.ExternalID, deliveryKey} {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		hash.Write(length[:])
		io.WriteString(hash, field)
	}
	var key storage.FileKey
	hash.Sum(key[:0])
	return key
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

// Отмена проверяется между чтениями. Блокирующий сетевой источник открывает клиент с тем же контекстом.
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
