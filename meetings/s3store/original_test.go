package s3store_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/IvanSaratov/meeting-assistant/meetings"
	"github.com/IvanSaratov/meeting-assistant/meetings/s3store"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

func testStore(t *testing.T, handler http.HandlerFunc) *s3store.OriginalStore {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := s3.New(s3.Options{
		Region:       "us-east-1",
		Credentials:  aws.AnonymousCredentials{},
		BaseEndpoint: aws.String(server.URL),
		UsePathStyle: true,
		HTTPClient:   server.Client(),
		Retryer:      retry.NewStandard(func(o *retry.StandardOptions) { o.MaxBackoff = time.Millisecond }),
	})
	store, err := s3store.NewOriginalStore(client, "originals")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	fmt.Fprintf(w, "<Error><Code>%s</Code></Error>", code)
}

func put(store *s3store.OriginalStore, key meetings.OriginalKey, body string) error {
	return store.Put(context.Background(), key, strings.NewReader(body), int64(len(body)), sha256.Sum256([]byte(body)))
}

func TestConcurrentConditionalPutAndOpen(t *testing.T) {
	var mu sync.Mutex
	var saved []byte
	var checksum string
	first := true
	key := meetings.OriginalKey{0xab}
	store := testStore(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/originals/ab"+strings.Repeat("0", 62) {
			t.Errorf("path %q", r.URL.Path)
		}
		switch r.Method {
		case http.MethodPut:
			b, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			sum := sha256.Sum256(b)
			wireChecksum := base64.StdEncoding.EncodeToString(sum[:])
			if r.Header.Get("If-None-Match") != "*" || r.Header.Get("X-Amz-Checksum-Sha256") != wireChecksum || r.ContentLength != 3 {
				t.Errorf("invalid conditional PUT: length %d, headers %v", r.ContentLength, r.Header)
				s3Error(w, 400, "BadDigest")
				return
			}
			if first {
				first = false
				s3Error(w, 409, "ConditionalRequestConflict")
				return
			}
			if saved != nil {
				s3Error(w, 412, "PreconditionFailed")
				return
			}
			saved, checksum = b, wireChecksum
		case http.MethodHead:
			if r.Header.Get("X-Amz-Checksum-Mode") != "ENABLED" {
				t.Error("HEAD omitted checksum mode")
			}
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
			w.Header().Set("X-Amz-Checksum-Type", "FULL_OBJECT")
			w.Header().Set("Content-Length", strconv.Itoa(len(saved)))
		case http.MethodGet:
			if saved == nil {
				s3Error(w, 404, "NoSuchKey")
				return
			}
			w.Header().Set("X-Amz-Checksum-Sha256", checksum)
			w.Write(saved)
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	})
	ctx := context.Background()
	if _, err := store.Open(ctx, key); !errors.Is(err, meetings.ErrOriginalNotFound) {
		t.Fatalf("Open missing key = %v", err)
	}
	start := make(chan struct{})
	results := make(chan error, 6)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			results <- put(store, key, "abc")
		}()
	}
	close(start)
	for i := 0; i < cap(results); i++ {
		if err := <-results; err != nil {
			t.Errorf("Put = %v", err)
		}
	}
	if err := put(store, key, "xyz"); !errors.Is(err, meetings.ErrOriginalConflict) {
		t.Errorf("different bytes = %v", err)
	}
	r, err := store.Open(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "abc" {
		t.Fatalf("read %q, err %v", b, err)
	}
}

func TestDuplicateHashesBytesWhenFullChecksumUnavailable(t *testing.T) {
	for _, mode := range []string{"absent", "composite"} {
		t.Run(mode, func(t *testing.T) {
			store := testStore(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPut:
					s3Error(w, 412, "PreconditionFailed")
				case http.MethodHead:
					w.Header().Set("Content-Length", "3")
					if mode == "composite" {
						w.Header().Set("X-Amz-Checksum-Sha256", "dGVzdA==-2")
						w.Header().Set("X-Amz-Checksum-Type", "COMPOSITE")
					}
				case http.MethodGet:
					io.WriteString(w, "abc")
				}
			})
			if err := put(store, meetings.OriginalKey{1}, "abc"); err != nil {
				t.Error(err)
			}
			if err := put(store, meetings.OriginalKey{1}, "xyz"); !errors.Is(err, meetings.ErrOriginalConflict) {
				t.Errorf("different bytes = %v", err)
			}
		})
	}
}

func TestS3ServiceErrorsPropagate(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodHead, http.MethodGet} {
		t.Run(method, func(t *testing.T) {
			store := testStore(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == method:
					s3Error(w, 403, "AccessDenied")
				case r.Method == http.MethodPut:
					s3Error(w, 412, "PreconditionFailed")
				case r.Method == http.MethodHead:
					w.Header().Set("Content-Length", "3")
				}
			})
			err := put(store, meetings.OriginalKey{1}, "abc")
			var apiErr smithy.APIError
			if !errors.As(err, &apiErr) || (apiErr.ErrorCode() != "AccessDenied" && apiErr.ErrorCode() != "Forbidden") {
				t.Fatalf("want SDK service error, got %v", err)
			}
		})
	}
}
