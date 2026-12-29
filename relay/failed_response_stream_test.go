package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An upstream that switched to SSE before failing sends its error status with
// an event-stream content type. That must not turn the request into a stream.
func TestFailedEventStreamResponseKeepsNonStreamRequest(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	message := []dto.Message{{Role: "user", Content: "hi"}}
	for _, tc := range []struct {
		name, path  string
		format      types.RelayFormat
		channelType int
		request     dto.Request
		relay       func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	}{
		{"chat", "/v1/chat/completions", types.RelayFormatOpenAI, constant.ChannelTypeOpenAI, &dto.GeneralOpenAIRequest{Model: "test-model", Messages: message}, TextHelper},
		{"claude", "/v1/messages", types.RelayFormatClaude, constant.ChannelTypeAnthropic, &dto.ClaudeRequest{Model: "test-model", Messages: []dto.ClaudeMessage{{Role: "user", Content: "hi"}}}, ClaudeHelper},
		{"gemini", "/v1beta/models/test-model:generateContent", types.RelayFormatGemini, constant.ChannelTypeGemini, &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}}}, GeminiHelper},
		{"image", "/v1/images/generations", types.RelayFormatOpenAIImage, constant.ChannelTypeOpenAI, &dto.ImageRequest{Model: "test-model", Prompt: "hi"}, ImageHelper},
		{"chat over responses", "/v1/chat/completions", types.RelayFormatOpenAI, constant.ChannelTypeOpenAI, &dto.GeneralOpenAIRequest{Model: "test-model", Messages: message}, func(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
			info.InitChannelMeta(c)
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)
			_, apiErr := textRequestViaResponses(c, info, adaptor, info.Request)
			return apiErr
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamURL, received := startClaudeUpstream(t, []claudeUpstreamReply{{status: http.StatusForbidden, contentType: "text/event-stream", body: `{"error":{"message":"insufficient quota","type":"new_api_error"}}`}})
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{}`))
			c.Request.Header.Set("Content-Type", "application/json")
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "test-model")
			common.SetContextKey(c, constant.ContextKeyChannelType, tc.channelType)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstreamURL)
			common.SetContextKey(c, constant.ContextKeyChannelKey, "test-key")
			info, err := relaycommon.GenRelayInfo(c, tc.format, tc.request, nil)
			require.NoError(t, err)

			apiErr := tc.relay(c, info)

			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusForbidden, apiErr.StatusCode, apiErr.Error())
			require.Len(t, received(), 1)
			assert.False(t, info.IsStream)
		})
	}
}
