package service

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"
)

// TaskMediaSignedURLTTL bounds the signed links handed to upstreams that fetch
// reference media while a task is submitted. A day covers their retries without
// extending access beyond the object's own retention.
const TaskMediaSignedURLTTL = 24 * time.Hour

// SignTaskMediaURLsInJSON replaces every JSON string that is exactly one of our
// public media URLs (TASK_MEDIA_PUBLIC_BASE_URL/<media key>) with a short-lived
// signed object-storage URL for the same key. Upstreams that download slowly
// through the public media domain fetch the bytes directly from storage
// instead. Other strings, URLs with a query and non-JSON bodies are returned
// unchanged; on a signing error the original body is returned with the error.
func SignTaskMediaURLsInJSON(ctx context.Context, raw []byte) ([]byte, int, error) {
	if !TaskMediaPublicEnabled() || len(raw) == 0 {
		return raw, 0, nil
	}
	base, err := taskMediaPublicBase()
	if err != nil {
		return raw, 0, nil
	}
	prefix := base + "/"
	// Cheap pre-check before decoding; JSON may also escape the slashes.
	if !bytes.Contains(raw, []byte(prefix)) && !bytes.Contains(raw, []byte(strings.ReplaceAll(prefix, "/", `\/`))) {
		return raw, 0, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return raw, 0, nil
	}
	storage, err := taskVideoCacheStorageFactory()
	if err != nil {
		return raw, 0, err
	}
	signed := map[string]string{}
	var signErr error
	var walk func(any) any
	walk = func(node any) any {
		switch typed := node.(type) {
		case map[string]any:
			for key, child := range typed {
				typed[key] = walk(child)
			}
		case []any:
			for index, child := range typed {
				typed[index] = walk(child)
			}
		case string:
			key, ok := strings.CutPrefix(typed, prefix)
			if !ok || !taskMediaKeyPattern.MatchString(key) {
				return typed
			}
			if link, done := signed[key]; done {
				return link
			}
			link, err := storage.SignedURL(ctx, key, TaskMediaSignedURLTTL, "", false)
			if err != nil || link == "" {
				signErr = err
				return typed
			}
			signed[key] = link
			return link
		}
		return node
	}
	value = walk(value)
	if signErr != nil {
		return raw, 0, signErr
	}
	if len(signed) == 0 {
		return raw, 0, nil
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return raw, 0, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), len(signed), nil
}
