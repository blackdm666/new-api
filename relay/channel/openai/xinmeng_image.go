package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"regexp"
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
func convertXinMengImageRequest(c *gin.Context, request dto.ImageRequest, modelName string) (map[string]json.RawMessage, error) {
	ctx := c.Request.Context()
	var form *multipart.Form
	if strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		form = c.Request.MultipartForm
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
	}
	// Checked before any reference image is stored: XinMeng answers a bad
	// response_format in English and silently draws a bad aspect_ratio as 1:1.
	aspectRatio, err := xinMengImageOptions(request, modelName)
	if err != nil {
		return nil, err
	}

	var references []string
	if form != nil {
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
			return nil, xinMengBadRequest("图片编辑接口需要参考图：用 image 或 image[] 上传图片文件，或在 image_urls 里填图片链接。本次未提交，不扣费")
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

var xinMengAspectRatioPattern = regexp.MustCompile(`^[1-9][0-9]*:[1-9][0-9]*$`)

// xinMengImageOptions checks response_format for every XinMeng image model and,
// for Midjourney, the aspect_ratio format its prompt --ar accepts (two positive
// integers and a half-width colon); it returns the aspect_ratio to forward.
func xinMengImageOptions(request dto.ImageRequest, modelName string) (json.RawMessage, error) {
	if format := strings.TrimSpace(request.ResponseFormat); format != "" && format != "url" && format != "b64_json" {
		return nil, xinMengBadRequest(fmt.Sprintf("response_format 只能是 url 或 b64_json，收到的是 %q。本次未提交，不扣费", xinMengShort(format)))
	}
	raw := request.Extra["aspect_ratio"]
	switch common.GetJsonType(raw) {
	case "unknown", "null":
		return nil, nil
	case "string":
	default:
		return nil, xinMengBadRequest(`aspect_ratio 要写成字符串，如 "16:9"。本次未提交，不扣费`)
	}
	var value string
	if err := common.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if strings.Contains(strings.ToLower(modelName), "midjourney") && !xinMengAspectRatioPattern.MatchString(value) {
		return nil, xinMengBadRequest(fmt.Sprintf(`aspect_ratio 格式不对，收到的是 %q：要写成半角冒号分隔的两个正整数，如 "16:9"、"2:3"，不支持 auto、小数和全角冒号。本次未提交，不扣费`, xinMengShort(value)))
	}
	return common.Marshal(value)
}

func xinMengShort(value string) string {
	if runes := []rune(value); len(runes) > 32 {
		return string(runes[:32]) + "…"
	}
	return value
}

func xinMengBadRequest(message string) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New(message), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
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
	return nil, xinMengBadRequest("参考图格式不对：image、images、image_urls 要填图片链接、data URL 或 base64 字符串，多张时写成字符串数组。本次未提交，不扣费")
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
		return "", xinMengBadRequest("参考图无法识别：要填 http(s) 图片链接、data URL 或 base64 图片数据。本次未提交，不扣费")
	}
	imageURL, err := uploadXinMengReferenceImage(ctx, bytes.NewReader(content))
	if err != nil {
		return "", xinMengReferenceImageError(err)
	}
	return imageURL, nil
}

func xinMengReferenceImageError(err error) error {
	if errors.Is(err, service.ErrUnsupportedReferenceImage) {
		return xinMengBadRequest("参考图只支持 PNG、JPEG、WebP 或 GIF。本次未提交，不扣费")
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
