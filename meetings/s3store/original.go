// Пакет s3store хранит оригиналы записей в S3-совместимом хранилище.
package s3store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// OriginalStore публикует неизменяемые объекты в одном бакете.
type OriginalStore struct {
	client *s3.Client
	bucket string
}

var _ meetings.OriginalStore = (*OriginalStore)(nil)

// NewOriginalStore принимает настроенный клиент и имя существующего бакета.
func NewOriginalStore(client *s3.Client, bucket string) (*OriginalStore, error) {
	if client == nil || strings.TrimSpace(bucket) == "" {
		return nil, errors.New("требуются клиент S3 и бакет для оригиналов")
	}
	return &OriginalStore{client: client, bucket: bucket}, nil
}

// Put создаёт объект условным запросом и проверяет уже сохранённые байты при повторе.
func (s *OriginalStore) Put(ctx context.Context, key meetings.OriginalKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:         aws.String(s.bucket),
		Key:            aws.String(key.String()),
		Body:           src,
		IfNoneMatch:    aws.String("*"),
		ContentLength:  aws.Int64(size),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(digest[:])),
	}, func(o *s3.Options) {
		o.Retryer = retry.AddWithErrorCodes(o.Retryer, "ConditionalRequestConflict", "Conflict")
	})
	if errorCode(err) != "PreconditionFailed" {
		return err
	}
	return s.checkExisting(ctx, key, size, digest)
}

func (s *OriginalStore) checkExisting(ctx context.Context, key meetings.OriginalKey, size int64, digest [sha256.Size]byte) error {
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket:       aws.String(s.bucket),
		Key:          aws.String(key.String()),
		ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		return err
	}
	if head.ContentLength != nil && *head.ContentLength != size {
		return meetings.ErrOriginalConflict
	}
	if head.ChecksumType != types.ChecksumTypeComposite && head.ChecksumSHA256 != nil {
		sum, err := base64.StdEncoding.DecodeString(*head.ChecksumSHA256)
		if err == nil && len(sum) == sha256.Size {
			if bytes.Equal(sum, digest[:]) {
				return nil
			}
			return meetings.ErrOriginalConflict
		}
	}
	// У объектов из совместимых хранилищ полная контрольная сумма бывает недоступна.
	r, err := s.Open(ctx, key)
	if err != nil {
		return err
	}
	defer r.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, r); err != nil {
		return err
	}
	if !bytes.Equal(hash.Sum(nil), digest[:]) {
		return meetings.ErrOriginalConflict
	}
	return nil
}

// Open открывает поток исходных байтов. Вызывающий код закрывает его после чтения.
func (s *OriginalStore) Open(ctx context.Context, key meetings.OriginalKey) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key.String()),
	})
	if err != nil {
		switch errorCode(err) {
		case "NoSuchKey", "NotFound":
			return nil, meetings.ErrOriginalNotFound
		}
		return nil, err
	}
	return out.Body, nil
}

func errorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}
