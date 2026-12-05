package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"
)

type s3ChatStorage struct {
	client *minio.Client
	bucket string
}

func (s *s3ChatStorage) Put(ctx context.Context, key string, data []byte) error {
	if len(data) > chatFileLimit {
		return fmt.Errorf("object exceeds %d byte limit", chatFileLimit)
	}
	_, err := s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{ContentType: "application/octet-stream"})
	return err
}

func (s *s3ChatStorage) Get(ctx context.Context, key string) ([]byte, error) {
	object, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, s3ChatStorageError(err)
	}
	defer object.Close()

	data, err := io.ReadAll(io.LimitReader(object, chatFileLimit+1))
	if err != nil {
		return nil, s3ChatStorageError(err)
	}
	if len(data) > chatFileLimit {
		return nil, fmt.Errorf("object exceeds %d byte limit", chatFileLimit)
	}
	return data, nil
}

func (s *s3ChatStorage) Delete(ctx context.Context, key string) error {
	return s3ChatStorageError(s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}))
}

func s3ChatStorageError(err error) error {
	if err == nil {
		return nil
	}
	var response minio.ErrorResponse
	if errors.As(err, &response) {
		switch response.Code {
		case "NoSuchKey", "NoSuchObject", "NotFound":
			return os.ErrNotExist
		}
	}
	return err
}

// openS3ChatStorageFromEnv returns nil, nil when S3 storage is not configured.
// NP_CHAT_S3_ENDPOINT accepts a host[:port] or an HTTP(S) URL. When set,
// NP_CHAT_S3_BUCKET, NP_CHAT_S3_ACCESS_KEY, and NP_CHAT_S3_SECRET_KEY are required.
func openS3ChatStorageFromEnv() (chatStorage, error) {
	endpoint := strings.TrimSpace(os.Getenv("NP_CHAT_S3_ENDPOINT"))
	if endpoint == "" {
		return nil, nil
	}
	bucket := strings.TrimSpace(os.Getenv("NP_CHAT_S3_BUCKET"))
	accessKey := os.Getenv("NP_CHAT_S3_ACCESS_KEY")
	secretKey := os.Getenv("NP_CHAT_S3_SECRET_KEY")
	if bucket == "" || strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return nil, errors.New("NP_CHAT_S3_ENDPOINT requires NP_CHAT_S3_BUCKET, NP_CHAT_S3_ACCESS_KEY, and NP_CHAT_S3_SECRET_KEY")
	}
	if err := s3utils.CheckValidBucketName(bucket); err != nil {
		return nil, fmt.Errorf("invalid NP_CHAT_S3_BUCKET: %w", err)
	}

	host, secure, err := parseChatS3Endpoint(endpoint)
	if err != nil {
		return nil, err
	}
	client, err := minio.New(host, &minio.Options{
		Creds:        credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure:       secure,
		Region:       strings.TrimSpace(os.Getenv("NP_CHAT_S3_REGION")),
		BucketLookup: minio.BucketLookupPath,
	})
	if err != nil {
		return nil, fmt.Errorf("create S3 client: %w", err)
	}
	return &s3ChatStorage{client: client, bucket: bucket}, nil
}

// Bare hosts default to HTTPS. Plain HTTP is accepted only for loopback endpoints.
func parseChatS3Endpoint(raw string) (string, bool, error) {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", false, errors.New("NP_CHAT_S3_ENDPOINT must be a host[:port] or an HTTP(S) URL without credentials, path, or query")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.Host, true, nil
	case "http":
		if chatS3LoopbackHost(u.Hostname()) {
			return u.Host, false, nil
		}
		return "", false, errors.New("NP_CHAT_S3_ENDPOINT must use HTTPS unless it is a loopback address")
	default:
		return "", false, errors.New("NP_CHAT_S3_ENDPOINT must use HTTP or HTTPS")
	}
}

func chatS3LoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
