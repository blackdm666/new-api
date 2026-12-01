package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Replaced in tests; production stores inputs as public reference media.
var uploadXinMengReferenceImage = service.UploadReferenceImage

func isXinMengImageRequest(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	modelName := info.GetUpstreamModelName()
	return common.IsImageGenerationModel(modelName) && common.IsXinMengImageModel(modelName)
}

// convertXinMengImageRequest builds the JSON body XinMeng accepts. XinMeng
// rejects undeclared properties, so GPT Image fields are dropped, and of the
// fields our DTO does not declare only aspect_ratio is forwarded. It reads
// reference images only by URL and its image field takes a single string
// capped at 2048 characters, so every reference image the client sends (image,
// images, image_urls, referenceImages or multipart files) is collected, stored
// as public media when inline, and sent as image for one image or image_urls
// for several.
func convertXinMengImageRequest(c *gin.Context, request dto.ImageRequest) (map[string]json.RawMessage, error) {
	ctx := c.Request.Context()
	var references []string
	if strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		form := c.Request.MultipartForm
		if form == nil {
			parsed, err := common.ParseMultipartFormReusable(c)
			if err != nil {
				return nil, fmt.Errorf("failed to parse multipart form: %w", err)
			}
			form = parsed
		}
		if values := form.Value["response_format"]; request.ResponseFormat == "" && len(values) > 0 {
			request.ResponseFormat = strings.TrimSpace(values[0])
		}
		if values := form.Value["aspect_ratio"]; len(values) > 0 && request.Extra["aspect_ratio"] == nil {
			encoded, err := common.Marshal(strings.TrimSpace(values[0]))
			if err != nil {
				return nil, err
			}
			if request.Extra == nil {
				request.Extra = map[string]json.RawMessage{}
			}
			request.Extra["aspect_ratio"] = encoded
		}
		for _, field := range []string{"image", "image[]", "image_urls", "image_urls[]"} {
			references = append(references, form.Value[field]...)
		}
		fields := make([]string, 0, len(form.File))
		for field := range form.File {
			if field == "image" || strings.HasPrefix(field, "image[") {
				fields = append(fields, field)
			}
		}
		slices.Sort(fields)
		for _, field := range fields {
			for _, header := range form.File[field] {
				file, err := header.Open()
				if err != nil {
					return nil, fmt.Errorf("failed to open image file: %w", err)
				}
				imageURL, err := uploadXinMengReferenceImage(ctx, file)
				_ = file.Close()
				if err != nil {
					return nil, xinMengReferenceImageError(err)
				}
				references = append(references, imageURL)
			}
		}
		if len(references) == 0 {
			return nil, types.NewErrorWithStatusCode(errors.New("image is required"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	for _, raw := range []json.RawMessage{request.Image, request.Images, request.Extra["image_urls"], request.Extra["referenceImages"]} {
		values, err := xinMengReferenceImageValues(raw)
		if err != nil {
			return nil, err
		}
		references = append(references, values...)
	}

	images := make([]string, 0, len(references))
	for _, reference := range references {
		if strings.TrimSpace(reference) == "" {
			continue
		}
		imageURL, err := xinMengReferenceImageURL(ctx, reference)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(images, imageURL) {
			images = append(images, imageURL)
		}
	}

	aspectRatio := request.Extra["aspect_ratio"]
	if t := common.GetJsonType(aspectRatio); t == "unknown" || t == "null" {
		aspectRatio = nil
	} else if t != "string" {
		return nil, types.NewErrorWithStatusCode(errors.New("aspect_ratio must be a string such as \"16:9\""), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request.Style = nil
	request.User = nil
	request.ExtraFields = nil
	request.Background = nil
	request.Moderation = nil
	request.OutputFormat = nil
	request.OutputCompression = nil
	request.PartialImages = nil
	request.Stream = nil
	request.Mask = nil
	request.InputFidelity = nil
	request.Watermark = nil
	request.WatermarkEnabled = nil
	request.UserId = nil
	request.Image = nil
	request.Images = nil
	encoded, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	var body map[string]json.RawMessage
	if err := common.Unmarshal(encoded, &body); err != nil {
		return nil, err
	}
	if aspectRatio != nil {
		body["aspect_ratio"] = aspectRatio
	}
	switch len(images) {
	case 0:
	case 1:
		body["image"], err = common.Marshal(images[0])
	default:
		body["image_urls"], err = common.Marshal(images)
	}
	if err != nil {
		return nil, err
	}
	return body, nil
}

// xinMengReferenceImageValues reads a reference image field that holds a
// string or an array of strings.
func xinMengReferenceImageValues(raw json.RawMessage) ([]string, error) {
	switch common.GetJsonType(raw) {
	case "unknown", "null":
		return nil, nil
	case "string":
		var value string
		if err := common.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return []string{value}, nil
	case "array":
		var values []string
		if err := common.Unmarshal(raw, &values); err == nil {
			return values, nil
		}
	}
	return nil, types.NewErrorWithStatusCode(errors.New("reference images must be an image URL, data URL or base64 string, or an array of them"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}

func xinMengReferenceImageURL(ctx context.Context, value string) (string, error) {
	value = strings.TrimSpace(value)
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return value, nil
	}
	payload := value
	if header, data, ok := strings.Cut(value, ","); ok && strings.HasPrefix(strings.ToLower(header), "data:") {
		payload = data
	}
	payload = strings.Join(strings.Fields(payload), "")
	content, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		content, err = base64.RawStdEncoding.DecodeString(payload)
	}
	if err != nil || len(content) == 0 {
		return "", types.NewErrorWithStatusCode(errors.New("image must be an HTTP(S) URL, a data URL or base64 image data"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	imageURL, err := uploadXinMengReferenceImage(ctx, bytes.NewReader(content))
	if err != nil {
		return "", xinMengReferenceImageError(err)
	}
	return imageURL, nil
}

func xinMengReferenceImageError(err error) error {
	if errors.Is(err, service.ErrUnsupportedReferenceImage) {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return fmt.Errorf("failed to store reference image: %w", err)
}

// xinMengRejectionHints mark XinMeng 502 failures caused by the request itself
// (parameters, content review, unreadable reference images); retrying them
// only makes the client wait for the same answer.
var xinMengRejectionHints = []string{
	"无效参数", "敏感", "未通过", "个性化", "提示词格式错误", "必须", "不被", "不支持",
	"not supported", "personalization code", "content safety", "can't process", "failed to download image",
}

// IsXinMengImageRejection reports whether an upstream error from a XinMeng
// image model must not be retried. Besides request rejections this covers a
// duplicate submission (429) and the 504 handoff, where XinMeng keeps running
// and charging the original task, so a retry would generate and charge again.
func IsXinMengImageRejection(info *relaycommon.RelayInfo, err *types.NewAPIError) bool {
	if err == nil || !isXinMengImageRequest(info) {
		return false
	}
	message := err.Error()
	switch err.StatusCode {
	case http.StatusBadRequest:
		return true
	case http.StatusTooManyRequests:
		return strings.Contains(message, "重复提交")
	case http.StatusGatewayTimeout:
		return strings.Contains(message, "image_async_handoff") || strings.Contains(message, "转后台")
	case http.StatusBadGateway:
		lower := strings.ToLower(message)
		return slices.ContainsFunc(xinMengRejectionHints, func(hint string) bool {
			return strings.Contains(lower, hint)
		})
	}
	return false
}
