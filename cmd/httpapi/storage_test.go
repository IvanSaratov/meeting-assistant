package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/IvanSaratov/meeting-assistant/meetings/storage"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/disk"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/postgres"
	"github.com/IvanSaratov/meeting-assistant/meetings/storage/s3"
)

func TestNewFileStore(t *testing.T) {
	env := map[string]string{"S3_USE_PATH_STYLE": "ignored"}
	get := func(name string) string { return env[name] }
	for _, mode := range []string{"", "postgres"} {
		env["FILE_STORE"] = mode
		store, err := newFileStore(nil, get)
		if _, ok := store.(*postgres.FileStore); err != nil || !ok {
			t.Fatalf("FILE_STORE=%q returned %T, %v", mode, store, err)
		}
	}
	env["FILE_STORE"] = "disk"
	env["FILE_STORE_DIR"] = filepath.Join(t.TempDir(), "files")
	store, err := newFileStore(nil, get)
	if _, ok := store.(*disk.FileStore); err != nil || !ok {
		t.Fatalf("disk store: %T, %v", store, err)
	}
	if info, err := os.Stat(env["FILE_STORE_DIR"]); err != nil || !info.IsDir() {
		t.Fatal("FILE_STORE_DIR was not created")
	}

	env = map[string]string{
		"FILE_STORE": "s3", "S3_BUCKET": "recordings", "S3_REGION": "test-region",
		"S3_ACCESS_KEY_ID": "test-id", "S3_SECRET_ACCESS_KEY": "test-secret",
	}
	store, err = newFileStore(nil, get)
	if _, ok := store.(*s3.FileStore); err != nil || !ok {
		t.Fatalf("s3 store: %T, %v", store, err)
	}
}

func TestS3FileStore(t *testing.T) {
	key := storage.FileKey{1}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != "/recordings/"+key.String() {
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL.Path)
		}
		auth := r.Header.Get("Authorization")
		if !strings.Contains(auth, "Credential=test-id/") || !strings.Contains(auth, "/test-region/s3/") ||
			r.Header.Get("X-Amz-Security-Token") != "test-token" {
			t.Error("S3 request lacks configured credentials or region")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	env := map[string]string{
		"FILE_STORE": "s3", "S3_ENDPOINT": server.URL, "S3_USE_PATH_STYLE": "true",
		"S3_BUCKET": "recordings", "S3_REGION": "test-region",
		"S3_ACCESS_KEY_ID": "test-id", "S3_SECRET_ACCESS_KEY": "test-secret", "S3_SESSION_TOKEN": "test-token",
	}
	store, err := newFileStore(nil, func(name string) string { return env[name] })
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Check(context.Background(), key); err != nil {
		t.Fatal(err)
	}
}

func TestFileStoreConfigErrors(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"FILE_STORE", "private"},
		{"FILE_STORE_DIR", ""},
		{"S3_REGION", ""},
		{"S3_BUCKET", " "},
		{"S3_ACCESS_KEY_ID", ""},
		{"S3_SECRET_ACCESS_KEY", ""},
		{"S3_USE_PATH_STYLE", "private"},
		{"S3_ENDPOINT", "ftp://private"},
		{"S3_ENDPOINT", "https://id:private@storage.example"},
	} {
		env := map[string]string{
			"FILE_STORE": "s3", "S3_BUCKET": "recordings", "S3_REGION": "test-region",
			"S3_ACCESS_KEY_ID": "test-id", "S3_SECRET_ACCESS_KEY": "private",
		}
		if tc.name == "FILE_STORE_DIR" {
			env["FILE_STORE"] = "disk"
		}
		env[tc.name] = tc.value
		store, err := newFileStore(nil, func(name string) string { return env[name] })
		if store != nil || err == nil || !strings.Contains(err.Error(), tc.name) || strings.Contains(err.Error(), "private") {
			t.Errorf("expected safe configuration error naming %s", tc.name)
		}
	}
}
