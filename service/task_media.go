package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
)

const TaskMediaMaxUploadBytes int64 = 100_000_000

var taskMediaKeyPattern = regexp.MustCompile(`^(task-videos/[0-9]{4}/[0-9]{2}/[a-f0-9]{64}\.(mp4|webm|mov)|reference-media/[a-f0-9-]{36}\.(mp4|webm|mov|mp3|wav|ogg|m4a|flac|png|jpg|webp|gif))$`)

// Public delivery is an explicit operator choice, not a relaxation of task,
// token or artifact authorization. Only stored media bytes become public.
func TaskMediaPublicEnabled() bool {
	return common.GetEnvOrDefaultBool("TASK_MEDIA_PUBLIC_ENABLED", false)
}

func TaskMediaPublicURL(key string) (string, error) {
	if !TaskMediaPublicEnabled() || !taskMediaKeyPattern.MatchString(key) {
		return "", errors.New("public media is unavailable")
	}
	base, err := taskMediaPublicBase()
	if err != nil {
		return "", err
	}
	return base + "/" + key, nil
}

func taskMediaPublicBase() (string, error) {
	base := strings.TrimRight(common.GetEnvOrDefaultString("TASK_MEDIA_PUBLIC_BASE_URL", ""), "/")
	parsed, err := url.Parse(base)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(base, "\r\n\\") {
		return "", errors.New("public media HTTPS base URL is not configured")
	}
	return base, nil
}

func PublicTaskVideoURL(task *model.Task) (string, error) {
	if task == nil || task.Status != model.TaskStatusSuccess || task.PrivateData.ResultStorageKind != "s3" || !strings.HasPrefix(task.PrivateData.ResultStorageKey, "task-videos/") || !strings.HasPrefix(task.PrivateData.ResultMimeType, "video/") {
		return "", errors.New("public video is unavailable")
	}
	return TaskMediaPublicURL(task.PrivateData.ResultStorageKey)
}

// PresentPublicTaskVideo applies one delivery policy after any model renderer.
// Provider metadata is retained; known result URL slots point to our one copy.
func PresentPublicTaskVideo(ctx context.Context, payload []byte, task *model.Task) ([]byte, error) {
	if !TaskMediaPublicEnabled() || task == nil || task.Status != model.TaskStatusSuccess {
		return payload, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	publicURL := TaskVideoDeliveryURL(ctx, task)
	var value map[string]any
	if err := common.Unmarshal(payload, &value); err != nil || value == nil {
		return nil, errors.New("invalid video result response")
	}
	for _, key := range []string{"url", "video_url", "result_url"} {
		value[key] = publicURL
	}
	for _, key := range []string{"content", "metadata"} {
		if nested, ok := value[key].(map[string]any); ok {
			for _, field := range []string{"url", "video_url", "result_url"} {
				if _, exists := nested[field]; exists {
					nested[field] = publicURL
				}
			}
		}
	}
	if _, err := PublicTaskVideoURL(task); err != nil {
		if source, ok := TaskVideoDirectContent(task); ok && source.ExpiresAt > 0 {
			value["expires_at"] = source.ExpiresAt
		}
	}
	return common.Marshal(value)
}

type MediaUploadRequest struct {
	Size     int64  `json:"size"`
	MimeType string `json:"mime_type"`
	SHA256   string `json:"sha256"`
}

type MediaUploadReceipt struct {
	URL       string            `json:"url"`
	UploadURL string            `json:"upload_url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt int64             `json:"expires_at"`
}

// IssueMediaUpload grants one write-once object, never bucket credentials or
// arbitrary key access. The Worker verifies the exact length, digest and MIME.
func IssueMediaUpload(request MediaUploadRequest) (*MediaUploadReceipt, error) {
	extensions := map[string]string{
		"video/mp4": "mp4", "video/webm": "webm", "video/quicktime": "mov",
		"audio/mpeg": "mp3", "audio/wav": "wav", "audio/ogg": "ogg", "audio/mp4": "m4a", "audio/flac": "flac",
		"image/png": "png", "image/jpeg": "jpg", "image/webp": "webp", "image/gif": "gif",
	}
	extension, ok := extensions[request.MimeType]
	digest, err := base64.RawURLEncoding.DecodeString(request.SHA256)
	if !ok || request.Size <= 0 || request.Size > TaskMediaMaxUploadBytes || err != nil || len(digest) != sha256.Size {
		return nil, errors.New("supported media MIME, SHA-256 and a size of 1–100000000 bytes are required")
	}
	secret := strings.TrimSpace(common.GetEnvOrDefaultString("TASK_VIDEO_WORKER_SECRET", ""))
	if len(secret) < 32 {
		return nil, errors.New("media upload signing is not configured")
	}
	key := "reference-media/" + uuid.NewString() + "." + extension
	publicURL, err := TaskMediaPublicURL(key)
	if err != nil {
		return nil, err
	}
	expires := time.Now().Add(10 * time.Minute).Unix()
	payload, err := common.Marshal(map[string]any{"key": key, "size": request.Size, "mime_type": request.MimeType, "sha256": request.SHA256, "expires": expires})
	if err != nil {
		return nil, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte("media-upload.v1." + encoded))
	ticket := encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return &MediaUploadReceipt{
		URL: publicURL, UploadURL: publicURL, Method: "PUT", ExpiresAt: expires,
		Headers: map[string]string{"Content-Type": request.MimeType, "X-Media-Upload-Token": ticket},
	}, nil
}

const referenceImageUploadTimeout = 60 * time.Second

var ErrUnsupportedReferenceImage = errors.New("reference image must be PNG, JPEG, WebP or GIF")

// UploadReferenceImage stores a client-supplied PNG, JPEG, WebP or GIF image
// as public reference media for providers that only fetch inputs by URL. It
// uses the same write-once ticket and Worker PUT as POST /v1/media/uploads, so
// the object follows the reference-media size limit and retention window.
func UploadReferenceImage(ctx context.Context, image io.ReadSeeker) (string, error) {
	head := make([]byte, 512)
	n, err := io.ReadFull(image, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", err
	}
	mimeType := http.DetectContentType(head[:n])
	switch mimeType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		return "", ErrUnsupportedReferenceImage
	}
	if _, err = image.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	digest := sha256.New()
	size, err := io.Copy(digest, image)
	if err != nil {
		return "", err
	}
	receipt, err := IssueMediaUpload(MediaUploadRequest{Size: size, MimeType: mimeType, SHA256: base64.RawURLEncoding.EncodeToString(digest.Sum(nil))})
	if err != nil {
		return "", err
	}
	if _, err = image.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	uploadCtx, cancel := context.WithTimeout(ctx, referenceImageUploadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(uploadCtx, receipt.Method, receipt.UploadURL, io.LimitReader(image, size))
	if err != nil {
		return "", err
	}
	req.ContentLength = size
	for name, value := range receipt.Headers {
		req.Header.Set(name, value)
	}
	resp, err := taskVideoWorkerDo(req)
	if err != nil {
		return "", fmt.Errorf("upload reference image: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("reference image upload returned status %d", resp.StatusCode)
	}
	return receipt.URL, nil
}
