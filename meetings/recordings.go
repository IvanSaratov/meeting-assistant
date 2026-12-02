package meetings

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/IvanSaratov/meeting-assistant/meetings/internal/audio"
)

var (
	ErrOriginalConflict  = errors.New("под ключом отправки уже сохранён другой оригинал")
	ErrOriginalNotFound  = errors.New("оригинал не найден")
	ErrRecordingTooLarge = errors.New("запись превышает лимит размера")
	ErrUnsupportedFormat = audio.ErrUnsupported
)

// OriginalKey адресует файл одной отправки одного владельца.
type OriginalKey [sha256.Size]byte

func (k OriginalKey) String() string { return hex.EncodeToString(k[:]) }

// OriginalStore публикует только целые оригиналы и сохраняет их исходные байты.
type OriginalStore interface {
	// Put получает поток с позиции 0, проверенный размер и SHA-256.
	// Одновременный повтор с теми же байтами успешен, с другими даёт ErrOriginalConflict.
	Put(ctx context.Context, key OriginalKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error
	Open(ctx context.Context, key OriginalKey) (io.ReadCloser, error)
}

// RecordingRegistration связывает полностью сохранённую запись с отправкой владельца.
type RecordingRegistration struct {
	Namespace   string
	OwnerID     int64
	DeliveryKey string
	Key         OriginalKey
	SHA256      [sha256.Size]byte
	Size        int64
	Format      string
}

// RecordingRegistry хранит встречи, их владельцев и задачи обработки.
type RecordingRegistry interface {
	// Register атомарно создаёт встречу и задачу created. Повтор возвращает прежний ID.
	Register(ctx context.Context, recording RecordingRegistration) (int64, error)
	// Original ищет ссылку только в указанном наборе данных и у указанного владельца.
	Original(ctx context.Context, namespace string, ownerID, meetingID int64) (OriginalKey, error)
}

// RecordingConfig задаёт одно активное хранилище для приёма встреч.
type RecordingConfig struct {
	// Namespace — постоянное имя набора данных. При переходе на новое хранилище укажите новое имя.
	Namespace string
	Originals OriginalStore
	Registry  RecordingRegistry
	// MaxBytes ограничивает размер одного оригинала. Нулевое значение выбирает 5 МиБ.
	MaxBytes int64
	// TempDir задаёт каталог для подготовки входного потока. По умолчанию используется системный.
	TempDir string
}

// NewRecordingService создаёт сервис для работы с профилями и готовыми записями.
func NewRecordingService(users UserStore, config RecordingConfig) (*Service, error) {
	if users == nil || config.Originals == nil || config.Registry == nil {
		return nil, errors.New("требуются хранилища пользователей, оригиналов и встреч")
	}
	if strings.TrimSpace(config.Namespace) == "" || !utf8.ValidString(config.Namespace) || strings.ContainsRune(config.Namespace, 0) {
		return nil, errors.New("требуется имя набора данных в UTF-8 без нулевых символов")
	}
	if config.MaxBytes < 0 {
		return nil, errors.New("отрицательный лимит размера записи")
	}
	if config.MaxBytes == 0 {
		config.MaxBytes = 5 << 20
	}
	return &Service{users: users, recordings: &config}, nil
}

// AcceptRecording сохраняет оригинал и регистрирует встречу с задачей обработки.
// Клиент повторяет ту же отправку с тем же ключом и полным содержимым файла.
func (s *Service) AcceptRecording(ctx context.Context, owner Identity, deliveryKey string, src io.Reader) (int64, error) {
	if s.recordings == nil {
		return 0, errors.New("приём записей не настроен")
	}
	if strings.TrimSpace(deliveryKey) == "" || src == nil {
		return 0, errors.New("требуются ключ отправки и поток записи")
	}
	user, err := s.GetOrCreateUser(ctx, owner)
	if err != nil {
		return 0, err
	}
	file, err := os.CreateTemp(s.recordings.TempDir, "meeting-recording-*")
	if err != nil {
		return 0, fmt.Errorf("подготовка оригинала: %w", err)
	}
	defer os.Remove(file.Name())
	defer file.Close()

	r := RecordingRegistration{
		Namespace: s.recordings.Namespace, OwnerID: user.ID, DeliveryKey: deliveryKey,
		Key: originalKey(s.recordings.Namespace, owner, deliveryKey),
	}
	r.Size, r.SHA256, err = copyRecording(ctx, src, file, s.recordings.MaxBytes)
	if err != nil {
		return 0, err
	}
	r.Format, err = audio.Detect(file, r.Size)
	if errors.Is(err, ErrUnsupportedFormat) {
		// Ключ мог занять корректный оригинал ещё до сбоя регистрации встречи.
		original, openErr := s.recordings.Originals.Open(ctx, r.Key)
		switch {
		case openErr == nil:
			original.Close()
			return 0, ErrOriginalConflict
		case !errors.Is(openErr, ErrOriginalNotFound):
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
	if err := s.recordings.Originals.Put(ctx, r.Key, file, r.Size, r.SHA256); err != nil {
		return 0, fmt.Errorf("сохранить оригинал: %w", err)
	}
	id, err := s.recordings.Registry.Register(ctx, r)
	if err != nil {
		return 0, fmt.Errorf("зарегистрировать встречу: %w", err)
	}
	return id, nil
}

// OpenOriginal открывает оригинал встречи владельца. Поток закрывает вызывающий код.
func (s *Service) OpenOriginal(ctx context.Context, owner Identity, meetingID int64) (io.ReadCloser, error) {
	if s.recordings == nil {
		return nil, errors.New("приём записей не настроен")
	}
	user, err := s.GetOrCreateUser(ctx, owner)
	if err != nil {
		return nil, err
	}
	key, err := s.recordings.Registry.Original(ctx, s.recordings.Namespace, user.ID, meetingID)
	if err != nil {
		return nil, err
	}
	return s.recordings.Originals.Open(ctx, key)
}

func originalKey(namespace string, owner Identity, deliveryKey string) OriginalKey {
	hash := sha256.New()
	for _, field := range []string{namespace, owner.Source, owner.ExternalID, deliveryKey} {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		hash.Write(length[:])
		io.WriteString(hash, field)
	}
	var key OriginalKey
	hash.Sum(key[:0])
	return key
}

func copyRecording(ctx context.Context, src io.Reader, dst io.Writer, limit int64) (int64, [sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	hash := sha256.New()
	reader := recordingReader{ctx, src}
	size, err := io.Copy(io.MultiWriter(dst, hash), io.LimitReader(reader, limit))
	if err != nil {
		return 0, digest, fmt.Errorf("прочитать оригинал: %w", err)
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
