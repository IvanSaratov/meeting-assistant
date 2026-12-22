package s3

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

type stubClient struct {
	putInput  *awss3.PutObjectInput
	headInput *awss3.HeadObjectInput
	getInput  *awss3.GetObjectInput
	options   awss3.Options
	head      awss3.HeadObjectOutput
	body      io.ReadCloser
	putErr    error
	headErr   error
	getErr    error
}

func (c *stubClient) PutObject(_ context.Context, in *awss3.PutObjectInput, options ...func(*awss3.Options)) (*awss3.PutObjectOutput, error) {
	c.putInput = in
	c.options.Retryer = aws.NopRetryer{}
	for _, apply := range options {
		apply(&c.options)
	}
	return &awss3.PutObjectOutput{}, c.putErr
}

func (c *stubClient) HeadObject(_ context.Context, in *awss3.HeadObjectInput, _ ...func(*awss3.Options)) (*awss3.HeadObjectOutput, error) {
	c.headInput = in
	return &c.head, c.headErr
}

func (c *stubClient) GetObject(_ context.Context, in *awss3.GetObjectInput, _ ...func(*awss3.Options)) (*awss3.GetObjectOutput, error) {
	c.getInput = in
	return &awss3.GetObjectOutput{Body: c.body}, c.getErr
}

func TestNewFileStore(t *testing.T) {
	client := new(awss3.Client)
	store, err := NewFileStore(client, "files")
	if err != nil || store == nil || store.client != client || store.bucket != "files" {
		t.Fatalf("unexpected store configuration: %+v, %v", store, err)
	}
	if _, err := NewFileStore(nil, "files"); err == nil {
		t.Error("accepted a nil client")
	}
	if _, err := NewFileStore(client, " "); err == nil {
		t.Error("accepted an empty bucket name")
	}
}

func TestConditionalPut(t *testing.T) {
	client := &stubClient{}
	store := FileStore{client: client, bucket: "files"}
	key := storage.FileKey{0xab}
	body := strings.NewReader("abc")
	digest := sha256.Sum256([]byte("abc"))
	if err := store.Put(context.Background(), key, body, body.Size(), digest); err != nil {
		t.Fatal(err)
	}
	in := client.putInput
	if in == nil || aws.ToString(in.Bucket) != "files" || aws.ToString(in.Key) != key.String() ||
		in.Body != body || aws.ToInt64(in.ContentLength) != body.Size() || aws.ToString(in.IfNoneMatch) != "*" ||
		aws.ToString(in.ChecksumSHA256) != base64.StdEncoding.EncodeToString(digest[:]) {
		t.Fatalf("unexpected PutObject input: %+v", in)
	}
	for _, code := range []string{"ConditionalRequestConflict", "Conflict"} {
		if !client.options.Retryer.IsErrorRetryable(&smithy.GenericAPIError{Code: code}) {
			t.Errorf("retry disabled for %s", code)
		}
	}
	if client.headInput != nil || client.getInput != nil {
		t.Fatal("successful write requested the stored object")
	}
}

func TestDuplicatePut(t *testing.T) {
	sum := sha256.Sum256([]byte("abc"))
	checksum := aws.String(base64.StdEncoding.EncodeToString(sum[:]))
	otherChecksum := aws.String(base64.StdEncoding.EncodeToString(make([]byte, sha256.Size)))
	denied := &smithy.GenericAPIError{Code: "AccessDenied"}
	for _, tc := range []struct {
		name      string
		head      awss3.HeadObjectOutput
		body      string
		getObject bool
		headErr   error
		getErr    error
		want      error
	}{
		{name: "checksum matches", head: awss3.HeadObjectOutput{ChecksumSHA256: checksum}},
		{name: "different size", head: awss3.HeadObjectOutput{ContentLength: aws.Int64(1)}, want: storage.ErrFileConflict},
		{name: "different checksum", head: awss3.HeadObjectOutput{ChecksumSHA256: otherChecksum}, want: storage.ErrFileConflict},
		{name: "checksum absent", body: "abc", getObject: true},
		{
			name: "composite checksum",
			head: awss3.HeadObjectOutput{ChecksumType: types.ChecksumTypeComposite, ChecksumSHA256: checksum},
			body: "xyz", getObject: true, want: storage.ErrFileConflict,
		},
		{name: "head fails", headErr: denied, want: denied},
		{name: "get fails", getObject: true, getErr: denied, want: denied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &stubClient{
				putErr:  &smithy.GenericAPIError{Code: "PreconditionFailed"},
				head:    tc.head,
				headErr: tc.headErr,
				getErr:  tc.getErr,
				body:    io.NopCloser(strings.NewReader(tc.body)),
			}
			store := FileStore{client: client, bucket: "files"}
			key := storage.FileKey{1}
			err := store.Put(context.Background(), key, strings.NewReader("abc"), 3, sum)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Put = %v, want %v", err, tc.want)
			}
			head := client.headInput
			if head == nil || aws.ToString(head.Bucket) != "files" || aws.ToString(head.Key) != key.String() || head.ChecksumMode != types.ChecksumModeEnabled {
				t.Fatalf("unexpected HeadObject input: %+v", head)
			}
			if (client.getInput != nil) != tc.getObject {
				t.Errorf("GetObject called: %t, want %t", client.getInput != nil, tc.getObject)
			}
		})
	}
}

func TestPutReturnsClientError(t *testing.T) {
	denied := &smithy.GenericAPIError{Code: "AccessDenied"}
	client := &stubClient{putErr: denied}
	store := FileStore{client: client, bucket: "files"}
	err := store.Put(context.Background(), storage.FileKey{}, strings.NewReader(""), 0, sha256.Sum256(nil))
	if !errors.Is(err, denied) || client.headInput != nil || client.getInput != nil {
		t.Fatalf("unexpected handling of PutObject error: %v", err)
	}
}

func TestCheckWithoutDownloadingObject(t *testing.T) {
	key := storage.FileKey{2}
	denied := &smithy.GenericAPIError{Code: "AccessDenied"}
	for _, tc := range []struct{ headErr, want error }{
		{nil, nil},
		{&smithy.GenericAPIError{Code: "NotFound"}, storage.ErrFileNotFound},
		{denied, denied},
	} {
		client := &stubClient{headErr: tc.headErr}
		store := FileStore{client: client, bucket: "files"}
		if err := store.Check(t.Context(), key); !errors.Is(err, tc.want) {
			t.Errorf("Check after HeadObject returned %v: got %v, want %v", tc.headErr, err, tc.want)
		}
		in := client.headInput
		if in == nil || aws.ToString(in.Bucket) != "files" || aws.ToString(in.Key) != key.String() || client.getInput != nil {
			t.Fatalf("unexpected object requests: head=%+v get=%+v", in, client.getInput)
		}
	}
}

func TestOpen(t *testing.T) {
	key := storage.FileKey{2}
	client := &stubClient{body: io.NopCloser(strings.NewReader("abc"))}
	store := FileStore{client: client, bucket: "files"}
	r, err := store.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	body, err := io.ReadAll(r)
	if err != nil || string(body) != "abc" {
		t.Fatalf("read %q, %v, want original bytes", body, err)
	}
	in := client.getInput
	if in == nil || aws.ToString(in.Bucket) != "files" || aws.ToString(in.Key) != key.String() {
		t.Fatalf("unexpected GetObject input: %+v", in)
	}
	for _, code := range []string{"NoSuchKey", "NotFound"} {
		client.getErr = &smithy.GenericAPIError{Code: code}
		if _, err := store.Open(context.Background(), key); !errors.Is(err, storage.ErrFileNotFound) {
			t.Errorf("Open for %s = %v, want ErrFileNotFound", code, err)
		}
	}
}
