package s3

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type objectClient interface {
	PutObject(context.Context, *awss3.PutObjectInput, ...func(*awss3.Options)) (*awss3.PutObjectOutput, error)
	HeadObject(context.Context, *awss3.HeadObjectInput, ...func(*awss3.Options)) (*awss3.HeadObjectOutput, error)
	GetObject(context.Context, *awss3.GetObjectInput, ...func(*awss3.Options)) (*awss3.GetObjectOutput, error)
}

// FileStore публикует неизменяемые объекты в одном бакете.
type FileStore struct {
	client objectClient
	bucket string
}

var _ storage.FileStore = (*FileStore)(nil)

// NewFileStore принимает настроенный клиент и имя существующего бакета.
func NewFileStore(client *awss3.Client, bucket string) (*FileStore, error) {
	if client == nil || strings.TrimSpace(bucket) == "" {
		return nil, errors.New("S3 client and bucket are required")
	}
	return &FileStore{client: client, bucket: bucket}, nil
}

// Put создаёт объект условным запросом и проверяет уже сохранённые байты при повторе.
func (s *FileStore) Put(ctx context.Context, key storage.FileKey, src io.ReadSeeker, size int64, digest [sha256.Size]byte) error {
	_, err := s.client.PutObject(ctx, &awss3.PutObjectInput{
		Bucket:         aws.String(s.bucket),
		Key:            aws.String(key.String()),
		Body:           src,
		IfNoneMatch:    aws.String("*"),
		ContentLength:  aws.Int64(size),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(digest[:])),
	}, func(o *awss3.Options) {
		o.Retryer = retry.AddWithErrorCodes(o.Retryer, "ConditionalRequestConflict", "Conflict")
	})
	if errorCode(err) != "PreconditionFailed" {
		return err
	}
	return s.checkExisting(ctx, key, size, digest)
}

func (s *FileStore) checkExisting(ctx context.Context, key storage.FileKey, size int64, digest [sha256.Size]byte) error {
	head, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{
		Bucket:       aws.String(s.bucket),
		Key:          aws.String(key.String()),
		ChecksumMode: types.ChecksumModeEnabled,
	})
	if err != nil {
		return err
	}
	if head.ContentLength != nil && *head.ContentLength != size {
		return storage.ErrFileConflict
	}
	if head.ChecksumType != types.ChecksumTypeComposite && head.ChecksumSHA256 != nil {
		sum, err := base64.StdEncoding.DecodeString(*head.ChecksumSHA256)
		if err == nil && len(sum) == sha256.Size {
			if bytes.Equal(sum, digest[:]) {
				return nil
			}
			return storage.ErrFileConflict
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
		return storage.ErrFileConflict
	}
	return nil
}

// Check проверяет наличие объекта без загрузки его содержимого.
func (s *FileStore) Check(ctx context.Context, key storage.FileKey) error {
	_, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key.String()),
	})
	return fileError(err)
}

// Open открывает поток исходных байтов. Вызывающий код закрывает его после чтения.
func (s *FileStore) Open(ctx context.Context, key storage.FileKey) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &awss3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key.String()),
	})
	if err != nil {
		return nil, fileError(err)
	}
	return out.Body, nil
}

func fileError(err error) error {
	switch errorCode(err) {
	case "NoSuchKey", "NotFound":
		return storage.ErrFileNotFound
	}
	return err
}

func errorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}
