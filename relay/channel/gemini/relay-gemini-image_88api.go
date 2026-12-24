package gemini

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// 88API: some Gemini image relays answer with the generated image as a
// fileData link instead of the inlineData official Gemini returns, and some
// answer a successful image request with text only. Clients that follow the
// official format read neither as an image, so the gateway downloads fileData
// images into inlineData, and an image request that still delivers no image
// fails without charge (and moves to the next channel when nothing was sent).

const (
	geminiFileDataImageMaxBytes   = 64 << 20
	geminiFileDataImageMaxCount   = 8
	geminiFileDataDownloadTimeout = 60 * time.Second
	geminiImageAlertWindow        = 24 * time.Hour

	geminiImageAlertFileData = "file_data"
	geminiImageAlertNoImage  = "no_image"
)

var errGeminiNoImage = errors.New("the model returned no image for this image request; this request is not charged, please retry")

// geminiRequestExpectsImage reports whether the response has to hold an image.
// Only the Gemini image models (names with "-image" or "banana", such as
// gemini-3-pro-image or gemini-nano-banana-3) can draw one, and they do unless
// responseModalities leaves IMAGE out. Clients also send IMAGE to text models
// such as gemini-3.1-pro-preview; those can only answer with text, so their
// answer is delivered as is.
func geminiRequestExpectsImage(info *relaycommon.RelayInfo) bool {
	if info == nil || !isGeminiImageModelName(info.OriginModelName) && !isGeminiImageModelName(info.UpstreamModelName) {
		return false
	}
	request, ok := info.Request.(*dto.GeminiChatRequest)
	if !ok || request == nil || len(request.GenerationConfig.ResponseModalities) == 0 {
		return true
	}
	for _, modality := range request.GenerationConfig.ResponseModalities {
		if strings.EqualFold(strings.TrimSpace(modality), "IMAGE") {
			return true
		}
	}
	return false
}

func isGeminiImageModelName(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "-image") || strings.Contains(lower, "banana")
}

// geminiResponseBlocked reports a response the upstream withheld for safety or
// policy. Those pass through unchanged: retrying another channel cannot change
// the verdict, and clients read the block reason from the response.
func geminiResponseBlocked(response *dto.GeminiChatResponse) bool {
	if response == nil {
		return false
	}
	if response.PromptFeedback != nil && response.PromptFeedback.BlockReason != nil {
		return true
	}
	for _, candidate := range response.Candidates {
		if candidate.FinishReason == nil {
			continue
		}
		switch *candidate.FinishReason {
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY", "IMAGE_PROHIBITED_CONTENT", "IMAGE_RECITATION":
			return true
		}
	}
	return false
}

// inlineGeminiFileDataImages rewrites every response part that carries an
// http(s) image as fileData into inlineData with the downloaded bytes. It edits
// the raw JSON so fields the DTOs do not model survive. A link that cannot be
// downloaded stays as fileData and is logged; the image count of the rewritten
// body then decides whether the request delivered an image.
func inlineGeminiFileDataImages(c *gin.Context, info *relaycommon.RelayInfo, body []byte) []byte {
	if !strings.Contains(string(body), "fileData") && !strings.Contains(string(body), "file_data") {
		return body
	}
	converted := 0
	gjson.GetBytes(body, "candidates").ForEach(func(candidateKey, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(partKey, part gjson.Result) bool {
			fileData := part.Get("fileData")
			fileDataField := "fileData"
			if !fileData.Exists() {
				fileData = part.Get("file_data")
				fileDataField = "file_data"
			}
			if !fileData.Exists() {
				return true
			}
			uri := strings.TrimSpace(fileData.Get("fileUri").String())
			if uri == "" {
				uri = strings.TrimSpace(fileData.Get("file_uri").String())
			}
			declaredMime := strings.TrimSpace(fileData.Get("mimeType").String())
			if declaredMime == "" {
				declaredMime = strings.TrimSpace(fileData.Get("mime_type").String())
			}
			lowerURI := strings.ToLower(uri)
			if !strings.HasPrefix(lowerURI, "https://") && !strings.HasPrefix(lowerURI, "http://") {
				return true
			}
			if declaredMime != "" && !strings.HasPrefix(strings.ToLower(declaredMime), "image/") {
				return true
			}
			if converted >= geminiFileDataImageMaxCount {
				return false
			}
			mimeType, data, err := downloadGeminiFileDataImage(c, uri, declaredMime)
			if err != nil {
				logger.LogWarn(c, common.LogText("gemini fileData image download failed (channel #%d): %s", info.ChannelId, common.LocalLogPreview(err.Error())))
				return true
			}
			partPath := fmt.Sprintf("candidates.%s.content.parts.%s", candidateKey.String(), partKey.String())
			updated, err := sjson.SetBytes(body, partPath+".inlineData", dto.GeminiInlineData{MimeType: mimeType, Data: data})
			if err == nil {
				updated, err = sjson.DeleteBytes(updated, partPath+"."+fileDataField)
			}
			if err != nil {
				logger.LogWarn(c, common.LogText("gemini fileData image rewrite failed (channel #%d): %s", info.ChannelId, err.Error()))
				return true
			}
			body = updated
			converted++
			info.RecordConversionDiagnostics(c, []types.ConversionDiagnostic{{
				Code:     "gemini_file_data_image_inlined",
				Path:     partPath,
				Message:  "upstream returned the image as a fileData link; the gateway downloaded it into inlineData",
				Severity: types.ConversionDiagnosticWarning,
				From:     types.RelayFormatGemini,
				To:       types.RelayFormatGemini,
			}})
			return true
		})
		return true
	})
	if converted > 0 {
		alertGeminiImageChannel(c, info, geminiImageAlertFileData)
	}
	return body
}

// downloadGeminiFileDataImage fetches one fileData image through the
// SSRF-protected client and returns its MIME type and base64 data.
func downloadGeminiFileDataImage(c *gin.Context, uri string, declaredMime string) (string, string, error) {
	if err := service.ValidateSSRFProtectedFetchURL(uri); err != nil {
		return "", "", fmt.Errorf("fileData url rejected: %w", err)
	}
	parent := context.Background()
	if c != nil && c.Request != nil {
		parent = c.Request.Context()
	}
	ctx, cancel := context.WithTimeout(parent, geminiFileDataDownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return "", "", err
	}
	resp, err := service.GetSSRFProtectedHTTPClient().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("download fileData image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("download fileData image: status %d", resp.StatusCode)
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, geminiFileDataImageMaxBytes+1))
	if err != nil {
		return "", "", fmt.Errorf("read fileData image: %w", err)
	}
	if len(payload) == 0 {
		return "", "", errors.New("fileData image is empty")
	}
	if len(payload) > geminiFileDataImageMaxBytes {
		return "", "", fmt.Errorf("fileData image exceeds %d bytes", geminiFileDataImageMaxBytes)
	}
	mimeType := declaredMime
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil && strings.HasPrefix(mediaType, "image/") {
		mimeType = mediaType
	}
	if !strings.HasPrefix(mimeType, "image/") {
		mimeType = http.DetectContentType(payload)
	}
	if !strings.HasPrefix(mimeType, "image/") {
		return "", "", fmt.Errorf("fileData link is not an image (%s)", mimeType)
	}
	return mimeType, base64.StdEncoding.EncodeToString(payload), nil
}

// geminiNoImageError is the failure for an image request whose response holds
// no image. Before anything reached the client it is a retryable upstream
// failure, so the next channel gets the request; afterwards it only ends the
// stream, which still releases the charge.
func geminiNoImageError(c *gin.Context, info *relaycommon.RelayInfo, streamStarted bool) *types.NewAPIError {
	// A client that already gave up (e.g. a slow channel ran past its timeout)
	// cancels the fileData download too; that is not the channel's fault.
	if c == nil || c.Request == nil || c.Request.Context().Err() == nil {
		alertGeminiImageChannel(c, info, geminiImageAlertNoImage)
	}
	if streamStarted {
		return types.NewErrorWithStatusCode(errGeminiNoImage, types.ErrorCodeEmptyResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(errGeminiNoImage, types.ErrorCodeEmptyResponse, http.StatusBadGateway)
}

// geminiImageAlertSent remembers alerts sent by this node when Redis is off.
var geminiImageAlertSent sync.Map

// geminiImageAlertNotify sends the alert; tests replace it.
var geminiImageAlertNotify = service.NotifyChannelWatchers

// alertGeminiImageChannel tells the channel watchers, at most once per channel
// per day for both kinds together (across all nodes when Redis is on), that a channel
// returned fileData images or image requests without an image, so its routing
// can be reviewed.
func alertGeminiImageChannel(c *gin.Context, info *relaycommon.RelayInfo, kind string) {
	if info == nil || info.ChannelMeta == nil || info.ChannelId <= 0 {
		return
	}
	channelId := info.ChannelId
	model := info.OriginModelName
	common.SysLog(common.LogText("gemini image channel anomaly: channel #%d, kind %s, model %s", channelId, kind, model))
	key := fmt.Sprintf("gemini_image_alert:%d", channelId)
	if common.RedisEnabled {
		claimed, err := common.RDB.SetNX(context.Background(), key, "1", geminiImageAlertWindow).Result()
		if err != nil || !claimed {
			return
		}
	} else {
		now := time.Now()
		if last, ok := geminiImageAlertSent.Load(key); ok && now.Sub(last.(time.Time)) < geminiImageAlertWindow {
			return
		}
		geminiImageAlertSent.Store(key, now)
	}
	subjectKey, contentKey := i18n.MsgGeminiImageFileDataSubject, i18n.MsgGeminiImageFileDataContent
	if kind == geminiImageAlertNoImage {
		subjectKey, contentKey = i18n.MsgGeminiImageNoImageSubject, i18n.MsgGeminiImageNoImageContent
	}
	channelName := ""
	if c != nil {
		channelName = common.GetContextKeyString(c, constant.ContextKeyChannelName)
	}
	params := map[string]any{"Name": channelName, "Id": channelId, "Model": model}
	go geminiImageAlertNotify(fmt.Sprintf("gemini_image_%s_%d", kind, channelId), func(lang string) (string, string) {
		return i18n.Translate(lang, subjectKey, params), i18n.Translate(lang, contentKey, params)
	})
}
