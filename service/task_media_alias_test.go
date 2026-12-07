package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const aliasVideoKey = "task-videos/2026/12/c6223cb7efd0acea817be01d9ab855041955f5db5fe25fc56c62d1ae76124acb.mp4"
const aliasImageKey = "reference-media/0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d.png"

func useTaskMediaAliases(t *testing.T) {
	t.Helper()
	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "true")
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.88api.net/media")
	t.Setenv("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", " https://assets.88api.ai/media/ , http://insecure.example/media, https://new-api-video-transfer.example.workers.dev/media")
}

func TestCanonicalTaskMediaURLsRewritesAliasLinks(t *testing.T) {
	useTaskMediaAliases(t)
	raw := []byte(`{"model":"m","n":1.50,"images":["https://assets.88api.ai/media/` + aliasImageKey + `","https://cdn.example.com/a.png"],` +
		`"metadata":{"referenceVideos":["https:\/\/new-api-video-transfer.example.workers.dev\/media\/` + aliasVideoKey + `"],` +
		`"keep":"https://assets.88api.ai/media/` + aliasImageKey + `?x=1","prompt":"see https://assets.88api.ai/media/` + aliasImageKey + `"}}`)
	out, count := CanonicalTaskMediaURLsInJSON(raw)
	assert.Equal(t, 2, count)
	text := string(out)
	assert.Contains(t, text, `"https://assets.88api.net/media/`+aliasImageKey+`"`)
	assert.Contains(t, text, `"https://assets.88api.net/media/`+aliasVideoKey+`"`)
	assert.Contains(t, text, `"https://cdn.example.com/a.png"`)
	assert.Contains(t, text, `"keep":"https://assets.88api.ai/media/`+aliasImageKey+`?x=1"`)
	assert.Contains(t, text, `"prompt":"see https://assets.88api.ai/media/`+aliasImageKey+`"`)
	// The rest of the body keeps its bytes: member order, number spelling, escapes.
	assert.True(t, strings.HasPrefix(text, `{"model":"m","n":1.50,"images":["https://assets.88api.net/media/`+aliasImageKey+`"`), text)
	assert.Contains(t, text, `"referenceVideos":["https://assets.88api.net/media/`+aliasVideoKey+`"],"keep"`)
}

func TestCanonicalTaskMediaURLsLeavesBodyAloneWithoutMatches(t *testing.T) {
	useTaskMediaAliases(t)
	for _, raw := range [][]byte{
		[]byte(`{"image":"https://assets.88api.net/media/` + aliasImageKey + `"}`),
		[]byte(`{"image":"https://assets.88api.ai/media/reference-media/not-a-key.png"}`),
		[]byte(`{"image":"http://insecure.example/media/` + aliasImageKey + `"}`),
		[]byte(`not json https://assets.88api.ai/media/` + aliasImageKey),
		nil,
	} {
		out, count := CanonicalTaskMediaURLsInJSON(raw)
		assert.Equal(t, 0, count)
		assert.Equal(t, raw, out)
	}
}

func TestCanonicalTaskMediaURLsNeedsConfiguration(t *testing.T) {
	raw := []byte(`{"image":"https://assets.88api.ai/media/` + aliasImageKey + `"}`)

	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "false")
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.88api.net/media")
	t.Setenv("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", "https://assets.88api.ai/media")
	out, count := CanonicalTaskMediaURLsInJSON(raw)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)

	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "true")
	t.Setenv("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", "")
	out, count = CanonicalTaskMediaURLsInJSON(raw)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)

	// An alias equal to the current base changes nothing.
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.88api.ai/media")
	t.Setenv("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", "https://assets.88api.ai/media")
	out, count = CanonicalTaskMediaURLsInJSON(raw)
	assert.Zero(t, count)
	assert.Equal(t, raw, out)
}

func TestCanonicalThenSignedTaskMediaURLs(t *testing.T) {
	signer := &taskMediaKeySigner{}
	useTaskMediaKeySigner(t, signer)
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.88api.net/media")
	t.Setenv("TASK_MEDIA_PUBLIC_ALIAS_BASE_URLS", "https://assets.88api.ai/media")
	raw := []byte(`{"images":["https://assets.88api.ai/media/` + aliasImageKey + `"]}`)
	canonical, count := CanonicalTaskMediaURLsInJSON(raw)
	require.Equal(t, 1, count)
	signed, signedCount, err := SignTaskMediaURLsInJSON(context.Background(), canonical)
	require.NoError(t, err)
	assert.Equal(t, 1, signedCount)
	assert.Equal(t, []string{aliasImageKey}, signer.keys)
	assert.Contains(t, string(signed), "r2.cloudflarestorage.com/bucket/"+aliasImageKey)
}
