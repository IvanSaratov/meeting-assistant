// Пакет s3store хранит оригиналы записей в S3-совместимом хранилище.
//
// Deprecated: используйте github.com/IvanSaratov/meeting-assistant/meetings/storage/s3.
package s3store

import (
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/s3"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

type OriginalStore = s3.OriginalStore

func NewOriginalStore(client *awss3.Client, bucket string) (*OriginalStore, error) {
	return s3.NewOriginalStore(client, bucket)
}
