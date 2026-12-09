package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"io"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
)

// MetadataStore хранит встречи и задачи обработки в PostgreSQL.
type MetadataStore struct{ db *sql.DB }

var _ storage.MetadataStore = (*MetadataStore)(nil)

func NewMetadataStore(db *sql.DB) *MetadataStore { return &MetadataStore{db: db} }

// Register одной транзакцией создаёт встречу и её задачу. Повтор возвращает прежний ID.
func (s *MetadataStore) Register(ctx context.Context, r storage.RecordingRegistration) (int64, error) {
	if s == nil || s.db == nil {
		return 0, errors.New("не задан пул соединений PostgreSQL")
	}
	// В уникальный индекс входят и набор данных, и полный ключ произвольной длины.
	// Отпечаток имени имеет фиксированный размер и однозначно отделён от ключа.
	ns := sha256.Sum256([]byte(r.Namespace))
	hash := sha256.New()
	hash.Write(ns[:])
	io.WriteString(hash, r.DeliveryKey)
	deliveryHash := hash.Sum(nil)

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	const insert = `INSERT INTO meetings (owner_id, namespace, delivery_hash, original_key, sha256, size_bytes, format)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (owner_id, delivery_hash) DO NOTHING RETURNING id`
	var id int64
	err = tx.QueryRowContext(ctx, insert, r.OwnerID, r.Namespace, deliveryHash, r.Key[:], r.SHA256[:], r.Size, r.Format).Scan(&id)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// В READ COMMITTED новый запрос уже видит параллельно зафиксированную встречу.
		var matches bool
		const find = `SELECT id, original_key = $4 AND sha256 = $5 AND size_bytes = $6
			FROM meetings WHERE owner_id = $1 AND namespace = $2 AND delivery_hash = $3`
		err = tx.QueryRowContext(ctx, find, r.OwnerID, r.Namespace, deliveryHash, r.Key[:], r.SHA256[:], r.Size).Scan(&id, &matches)
		if err == nil && !matches {
			return 0, storage.ErrFileConflict
		}
	case err == nil:
		_, err = tx.ExecContext(ctx, "INSERT INTO processing_tasks (meeting_id, state) VALUES ($1, $2)", id, meetings.StateCreated)
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// FileKey возвращает ключ файла только владельцу и в активном наборе данных.
func (s *MetadataStore) FileKey(ctx context.Context, namespace string, ownerID, meetingID int64) (storage.FileKey, error) {
	var key storage.FileKey
	if s == nil || s.db == nil {
		return key, errors.New("не задан пул соединений PostgreSQL")
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT original_key FROM meetings WHERE id = $1 AND owner_id = $2 AND namespace = $3`,
		meetingID, ownerID, namespace).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return key, storage.ErrFileNotFound
	}
	if err != nil {
		return key, err
	}
	return decodeFileKey(raw)
}

func decodeFileKey(raw []byte) (storage.FileKey, error) {
	var key storage.FileKey
	if len(raw) != len(key) {
		return key, errors.New("некорректная длина ключа оригинала в PostgreSQL")
	}
	copy(key[:], raw)
	return key, nil
}
