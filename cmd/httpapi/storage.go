package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/s3"
	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

func newFileStore(db *sql.DB, get func(string) string) (storage.FileStore, error) {
	switch strings.TrimSpace(get("FILE_STORE")) {
	case "", "postgres":
		return postgres.NewFileStore(db), nil
	case "disk":
		store, err := disk.NewFileStore(strings.TrimSpace(get("FILE_STORE_DIR")))
		if err != nil {
			return nil, errors.New("cannot open FILE_STORE_DIR")
		}
		return store, nil
	case "s3":
		return newS3FileStore(get)
	default:
		return nil, errors.New("FILE_STORE must be postgres, disk or s3")
	}
}

func newS3FileStore(get func(string) string) (storage.FileStore, error) {
	for _, name := range []string{"S3_BUCKET", "S3_REGION", "S3_ACCESS_KEY_ID", "S3_SECRET_ACCESS_KEY"} {
		if strings.TrimSpace(get(name)) == "" {
			return nil, fmt.Errorf("%s is required for S3", name)
		}
	}
	creds := aws.Credentials{
		AccessKeyID:     get("S3_ACCESS_KEY_ID"),
		SecretAccessKey: get("S3_SECRET_ACCESS_KEY"),
		SessionToken:    get("S3_SESSION_TOKEN"),
	}
	opts := awss3.Options{
		Region: get("S3_REGION"),
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return creds, nil
		}),
	}
	if endpoint := get("S3_ENDPOINT"); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
			u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.New("invalid S3_ENDPOINT")
		}
		opts.BaseEndpoint = aws.String(endpoint)
	}
	if value := get("S3_USE_PATH_STYLE"); value != "" {
		pathStyle, err := strconv.ParseBool(value)
		if err != nil {
			return nil, errors.New("S3_USE_PATH_STYLE must be a boolean")
		}
		opts.UsePathStyle = pathStyle
	}
	return s3.NewFileStore(awss3.New(opts), get("S3_BUCKET"))
}
