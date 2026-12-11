package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestChatS3Endpoint(t *testing.T) {
	for _, tc := range []struct {
		input, host string
		tls, valid  bool
	}{
		{"minio.example.test:9000", "minio.example.test:9000", true, true},
		{"http://127.0.0.1:9000", "127.0.0.1:9000", false, true},
		{"http://minio.example.test:9000", "", false, false},
		{"https://user:pass@minio.example.test", "", false, false},
		{"https://minio.example.test/bucket", "", false, false},
	} {
		t.Run(tc.input, func(t *testing.T) {
			host, tls, err := parseChatS3Endpoint(tc.input)
			if (err == nil) != tc.valid || host != tc.host || tls != tc.tls {
				t.Fatalf("unexpected endpoint parse: host=%q tls=%v err=%v", host, tls, err)
			}
		})
	}
}

func TestChatS3RoundTrip(t *testing.T) {
	if os.Getenv("NP_TEST_CHAT_S3") != "1" {
		t.Skip("requires a configured private S3 test bucket")
	}
	storage, err := openS3ChatStorageFromEnv()
	if err != nil || storage == nil {
		t.Fatalf("S3 test setup: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	key := "np-smoke-" + newUUID() + ".bin"
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := storage.Delete(cleanupCtx, key); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error("could not remove the S3 smoke-test object")
		}
	})
	want := []byte("НавигаторПедагога — тест приватного хранилища\n")
	if err := storage.Put(ctx, key, want); err != nil {
		t.Fatal("could not upload the S3 smoke-test object")
	}
	got, err := storage.Get(ctx, key)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("could not read back the S3 smoke-test object")
	}
	if err := storage.Delete(ctx, key); err != nil {
		t.Fatal("could not remove the S3 smoke-test object")
	}
	if _, err := storage.Get(ctx, key); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted smoke-test object did not return not-found")
	}
}
