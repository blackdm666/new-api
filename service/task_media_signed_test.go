package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service/invoicefile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type taskMediaKeySigner struct {
	invoicefile.Storage
	keys []string
	ttl  time.Duration
	err  error
}

func (s *taskMediaKeySigner) SignedURL(_ context.Context, key string, ttl time.Duration, filename string, inline bool) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.keys = append(s.keys, key)
	s.ttl = ttl
	return "https://acct.r2.cloudflarestorage.com/bucket/" + key + "?X-Amz-Signature=abc&x-id=GetObject", nil
}

func useTaskMediaKeySigner(t *testing.T, signer *taskMediaKeySigner) {
	t.Helper()
	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "true")
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.example.com/media")
	previousFactory := taskVideoCacheStorageFactory
	taskVideoCacheStorageFactory = func() (invoicefile.Storage, error) { return signer, nil }
	t.Cleanup(func() { taskVideoCacheStorageFactory = previousFactory })
}

const (
	signedTestImage = "reference-media/0b6f2f5e-2f42-4a8e-9d0e-6a1d3c5b7e90.png"
	signedTestVideo = "reference-media/9a1b2c3d-4e5f-4a6b-8c7d-0e1f2a3b4c5d.mp4"
)

func TestSignTaskMediaURLsInJSONReplacesOnlyExactPublicMediaURLs(t *testing.T) {
	signer := &taskMediaKeySigner{}
	useTaskMediaKeySigner(t, signer)
	raw := []byte(`{"model":"m","seed":4294967295,"content":[` +
		`{"type":"text","text":"see https://assets.example.com/media/` + signedTestImage + ` here"},` +
		`{"type":"image_url","image_url":{"url":"https://assets.example.com/media/` + signedTestImage + `"},"role":"reference_image"},` +
		`{"type":"image_url","image_url":{"url":"https://assets.example.com/media/` + signedTestImage + `"},"role":"reference_image"},` +
		`{"type":"video_url","video_url":{"url":"https://assets.example.com/media/` + signedTestVideo + `"}},` +
		`{"type":"image_url","image_url":{"url":"https://assets.example.com/media/` + signedTestImage + `?x=1"}},` +
		`{"type":"image_url","image_url":{"url":"https://other.example.com/media/` + signedTestImage + `"}},` +
		`{"type":"image_url","image_url":{"url":"https://assets.example.com/media/private/a.png"}}]}`)

	out, count, err := SignTaskMediaURLsInJSON(context.Background(), raw)

	require.NoError(t, err)
	assert.Equal(t, 2, count)
	assert.Equal(t, []string{signedTestImage, signedTestVideo}, signer.keys)
	assert.Equal(t, TaskMediaSignedURLTTL, signer.ttl)
	text := string(out)
	assert.Contains(t, text, `"seed":4294967295`)
	assert.Contains(t, text, `"url":"https://acct.r2.cloudflarestorage.com/bucket/`+signedTestImage+`?X-Amz-Signature=abc&x-id=GetObject"`)
	assert.Contains(t, text, `/bucket/`+signedTestVideo+`?`)
	assert.Contains(t, text, `"text":"see https://assets.example.com/media/`+signedTestImage+` here"`)
	assert.Contains(t, text, `https://assets.example.com/media/`+signedTestImage+`?x=1`)
	assert.Contains(t, text, `https://other.example.com/media/`+signedTestImage)
	assert.Contains(t, text, `https://assets.example.com/media/private/a.png`)
	assert.Equal(t, 2, strings.Count(text, "/bucket/"+signedTestImage))
}

func TestSignTaskMediaURLsInJSONLeavesBodyWithoutPublicMedia(t *testing.T) {
	signer := &taskMediaKeySigner{}
	useTaskMediaKeySigner(t, signer)
	raw := []byte(`{"model":"m","content":[{"type":"image_url","image_url":{"url":"https://cdn.example.com/a.png"}}]}`)

	out, count, err := SignTaskMediaURLsInJSON(context.Background(), raw)

	require.NoError(t, err)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)
	assert.Empty(t, signer.keys)
}

func TestSignTaskMediaURLsInJSONKeepsBodyWhenSigningFails(t *testing.T) {
	signer := &taskMediaKeySigner{err: errors.New("r2 unavailable")}
	useTaskMediaKeySigner(t, signer)
	raw := []byte(`{"images":["https://assets.example.com/media/` + signedTestImage + `"]}`)

	out, count, err := SignTaskMediaURLsInJSON(context.Background(), raw)

	require.Error(t, err)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)
}

func TestSignTaskMediaURLsInJSONDisabledWithoutPublicMedia(t *testing.T) {
	signer := &taskMediaKeySigner{}
	useTaskMediaKeySigner(t, signer)
	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "false")
	raw := []byte(`{"images":["https://assets.example.com/media/` + signedTestImage + `"]}`)

	out, count, err := SignTaskMediaURLsInJSON(context.Background(), raw)

	require.NoError(t, err)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)
	assert.Empty(t, signer.keys)
}

func TestSignTaskMediaURLsInJSONIgnoresNonJSON(t *testing.T) {
	signer := &taskMediaKeySigner{}
	useTaskMediaKeySigner(t, signer)
	raw := []byte("plain https://assets.example.com/media/" + signedTestImage)

	out, count, err := SignTaskMediaURLsInJSON(context.Background(), raw)

	require.NoError(t, err)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)
}
