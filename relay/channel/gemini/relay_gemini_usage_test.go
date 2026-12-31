package gemini

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamResponseGeminiChat2OpenAIAttachesUsageMetadata(t *testing.T) {
	t.Parallel()

	withUsage, isStop := streamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{{
			Content: dto.GeminiChatContent{
				Role:  "model",
				Parts: []dto.GeminiPart{{Text: "hello"}},
			},
		}},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:     3868,
			CandidatesTokenCount: 0,
			TotalTokenCount:      3868,
		},
	})
	require.False(t, isStop)
	require.NotNil(t, withUsage)
	require.NotNil(t, withUsage.Usage)
	require.Equal(t, 3868, withUsage.Usage.PromptTokens)
	require.Equal(t, 3868, withUsage.Usage.TotalTokens)
	require.NotNil(t, withUsage.Usage.BillingUsage)
	require.Equal(t, dto.BillingUsageSourceGeminiChat, withUsage.Usage.BillingUsage.Source)
	require.Equal(t, dto.BillingUsageSemanticGemini, withUsage.Usage.BillingUsage.Semantic)
	require.NotNil(t, withUsage.Usage.BillingUsage.GeminiUsageMetadata)
	require.Equal(t, 3868, withUsage.Usage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
	require.False(t, withUsage.Usage.BillingUsage.Estimated)

	withoutUsage, _ := streamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{{
			Content: dto.GeminiChatContent{
				Role:  "model",
				Parts: []dto.GeminiPart{{Text: "hello"}},
			},
		}},
	})
	require.NotNil(t, withoutUsage)
	require.Nil(t, withoutUsage.Usage)
}

func TestGeminiChatStreamHandlerClaudeFirstFrameUsesUpstreamUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatClaude,
		OriginModelName: "gemini-2.5-flash",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-2.5-flash",
		},
		ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{
			LastMessagesType: relaycommon.LastMessageTypeNone,
		},
	}
	info.SetEstimatePromptTokens(4994)

	chunkData, err := common.Marshal(dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{{
			Content: dto.GeminiChatContent{
				Role:  "model",
				Parts: []dto.GeminiPart{{Text: "hello"}},
			},
		}},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount: 3868,
			TotalTokenCount:  3868,
		},
	})
	require.NoError(t, err)
	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader([]byte("data: " + string(chunkData) + "\n" + "data: [DONE]\n"))),
	}

	usage, newAPIError := GeminiChatStreamHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 3868, usage.PromptTokens)

	var startUsage, deltaUsage *dto.ClaudeUsage
	for line := range strings.SplitSeq(recorder.Body.String(), "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data: ")
		if !ok {
			continue
		}
		var event dto.ClaudeResponse
		if err := common.UnmarshalJsonStr(payload, &event); err != nil {
			continue
		}
		switch event.Type {
		case "message_start":
			if event.Message != nil {
				startUsage = event.Message.Usage
			}
		case "message_delta":
			deltaUsage = event.Usage
		}
	}

	require.NotNil(t, startUsage)
	require.Equal(t, 3868, startUsage.InputTokens)
	require.NotNil(t, startUsage.BillingUsage)
	require.Equal(t, dto.BillingUsageSourceGeminiChat, startUsage.BillingUsage.Source)
	require.Equal(t, dto.BillingUsageSemanticGemini, startUsage.BillingUsage.Semantic)
	require.NotNil(t, startUsage.BillingUsage.GeminiUsageMetadata)
	require.Equal(t, 3868, startUsage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
	require.False(t, startUsage.BillingUsage.Estimated)

	require.NotNil(t, deltaUsage)
	require.Equal(t, 3868, deltaUsage.InputTokens)
	require.NotNil(t, deltaUsage.BillingUsage)
	require.Equal(t, dto.BillingUsageSourceGeminiChat, deltaUsage.BillingUsage.Source)
	require.Equal(t, dto.BillingUsageSemanticGemini, deltaUsage.BillingUsage.Semantic)
	require.NotNil(t, deltaUsage.BillingUsage.GeminiUsageMetadata)
	require.Equal(t, 3868, deltaUsage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
}

func TestGeminiChatHandlerCompletionTokensExcludeToolUsePromptTokens(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatGemini,
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}

	payload := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "ok"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        151,
			ToolUsePromptTokenCount: 18329,
			CandidatesTokenCount:    1089,
			ThoughtsTokenCount:      1120,
			TotalTokenCount:         20689,
		},
	}

	body, err := common.Marshal(payload)
	require.NoError(t, err)

	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiChatHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 18480, usage.PromptTokens)
	require.Equal(t, 2209, usage.CompletionTokens)
	require.Equal(t, 20689, usage.TotalTokens)
	require.Equal(t, 1120, usage.CompletionTokenDetails.ReasoningTokens)
}

func TestGeminiStreamHandlerCompletionTokensExcludeToolUsePromptTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}

	chunk := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "partial"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        151,
			ToolUsePromptTokenCount: 18329,
			CandidatesTokenCount:    1089,
			ThoughtsTokenCount:      1120,
			TotalTokenCount:         20689,
		},
	}

	chunkData, err := common.Marshal(chunk)
	require.NoError(t, err)

	streamBody := []byte("data: " + string(chunkData) + "\n" + "data: [DONE]\n")
	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(streamBody)),
	}

	usage, newAPIError := geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
		return true
	})
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 18480, usage.PromptTokens)
	require.Equal(t, 2209, usage.CompletionTokens)
	require.Equal(t, 20689, usage.TotalTokens)
	require.Equal(t, 1120, usage.CompletionTokenDetails.ReasoningTokens)
}

func TestGeminiTextGenerationHandlerPromptTokensIncludeToolUsePromptTokens(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3-flash-preview:generateContent", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}

	payload := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "ok"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        151,
			ToolUsePromptTokenCount: 18329,
			CandidatesTokenCount:    1089,
			ThoughtsTokenCount:      1120,
			TotalTokenCount:         20689,
		},
	}

	body, err := common.Marshal(payload)
	require.NoError(t, err)

	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiTextGenerationHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 18480, usage.PromptTokens)
	require.Equal(t, 2209, usage.CompletionTokens)
	require.Equal(t, 20689, usage.TotalTokens)
	require.Equal(t, 1120, usage.CompletionTokenDetails.ReasoningTokens)
}

func TestGeminiChatHandlerUsesEstimatedPromptTokensWhenUsagePromptMissing(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatGemini,
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}
	info.SetEstimatePromptTokens(20)

	payload := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "ok"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        0,
			ToolUsePromptTokenCount: 0,
			CandidatesTokenCount:    90,
			ThoughtsTokenCount:      10,
			TotalTokenCount:         110,
		},
	}

	body, err := common.Marshal(payload)
	require.NoError(t, err)

	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiChatHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 20, usage.PromptTokens)
	require.Equal(t, 100, usage.CompletionTokens)
	require.Equal(t, 110, usage.TotalTokens)
}

func TestGeminiStreamHandlerUsesEstimatedPromptTokensWhenUsagePromptMissing(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}
	info.SetEstimatePromptTokens(20)

	chunk := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "partial"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        0,
			ToolUsePromptTokenCount: 0,
			CandidatesTokenCount:    90,
			ThoughtsTokenCount:      10,
			TotalTokenCount:         110,
		},
	}

	chunkData, err := common.Marshal(chunk)
	require.NoError(t, err)

	streamBody := []byte("data: " + string(chunkData) + "\n" + "data: [DONE]\n")
	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(streamBody)),
	}

	usage, newAPIError := geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
		return true
	})
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 20, usage.PromptTokens)
	require.Equal(t, 100, usage.CompletionTokens)
	require.Equal(t, 110, usage.TotalTokens)
}

func TestGeminiTextGenerationHandlerUsesEstimatedPromptTokensWhenUsagePromptMissing(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3-flash-preview:generateContent", nil)

	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}
	info.SetEstimatePromptTokens(20)

	payload := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "ok"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount:        0,
			ToolUsePromptTokenCount: 0,
			CandidatesTokenCount:    90,
			ThoughtsTokenCount:      10,
			TotalTokenCount:         110,
		},
	}

	body, err := common.Marshal(payload)
	require.NoError(t, err)

	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiTextGenerationHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 20, usage.PromptTokens)
	require.Equal(t, 100, usage.CompletionTokens)
	require.Equal(t, 110, usage.TotalTokens)
}

func TestGeminiChatHandlerMissingUsageMetadataBuildsEstimatedBillingUsage(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatGemini,
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}
	info.SetEstimatePromptTokens(20)

	body := []byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]}}]}`)
	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiChatHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 20, usage.PromptTokens)
	require.NotNil(t, usage.BillingUsage)
	require.True(t, usage.BillingUsage.Estimated)
	require.Equal(t, dto.BillingUsageSourceGeminiChat, usage.BillingUsage.Source)
	require.Equal(t, dto.BillingUsageSemanticGemini, usage.BillingUsage.Semantic)
	require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
	require.Equal(t, usage.PromptTokens, usage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
	require.Equal(t, usage.CompletionTokens, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
	require.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
}

func TestGeminiStreamHandlerPromptOnlyUsageMetadataEstimatesCompletionTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	for _, tc := range []struct {
		name      string
		part      dto.GeminiPart
		usageText string
	}{
		{"text", dto.GeminiPart{Text: "partial streamed answer before disconnect"}, "partial streamed answer before disconnect"},
		// An agent turn that only calls a tool still produced output tokens.
		{"function call", dto.GeminiPart{FunctionCall: &dto.FunctionCall{FunctionName: "read_file", Arguments: map[string]any{"path": "main.go"}}}, `read_file{"path":"main.go"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			info := &relaycommon.RelayInfo{
				OriginModelName: "gemini-3-flash-preview",
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gemini-3-flash-preview",
				},
			}
			info.SetEstimatePromptTokens(20)

			// Simulates a client aborting the stream before the final chunk: output was
			// streamed but the last observed usageMetadata only carries prompt tokens.
			chunk := dto.GeminiChatResponse{
				Candidates: []dto.GeminiChatCandidate{
					{
						Content: dto.GeminiChatContent{
							Role:  "model",
							Parts: []dto.GeminiPart{tc.part},
						},
					},
				},
				UsageMetadata: dto.GeminiUsageMetadata{
					PromptTokenCount: 151,
					TotalTokenCount:  151,
				},
			}

			chunkData, err := common.Marshal(chunk)
			require.NoError(t, err)

			streamBody := []byte("data: " + string(chunkData) + "\n" + "data: [DONE]\n")
			resp := &http.Response{
				Body: io.NopCloser(bytes.NewReader(streamBody)),
			}

			usage, newAPIError := geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
				return true
			})
			require.Nil(t, newAPIError)
			require.NotNil(t, usage)
			require.Equal(t, 151, usage.PromptTokens)
			require.Equal(t, tokenkit.Estimate("gemini-3-flash-preview", tc.usageText), usage.CompletionTokens)
			require.Greater(t, usage.CompletionTokens, 0)
			require.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
			require.NotNil(t, usage.BillingUsage)
			require.True(t, usage.BillingUsage.Estimated)
			require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
			require.Equal(t, usage.CompletionTokens, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
		})
	}
}

func TestGeminiChatHandlerPromptOnlyUsageMetadataEstimatesCompletionTokens(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	info := &relaycommon.RelayInfo{
		RelayFormat:     types.RelayFormatGemini,
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}

	payload := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{
				Content: dto.GeminiChatContent{
					Role: "model",
					Parts: []dto.GeminiPart{
						{Text: "answer text without candidate token count"},
					},
				},
			},
		},
		UsageMetadata: dto.GeminiUsageMetadata{
			PromptTokenCount: 151,
			TotalTokenCount:  151,
		},
	}

	body, err := common.Marshal(payload)
	require.NoError(t, err)

	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(body)),
	}

	usage, newAPIError := GeminiChatHandler(c, info, resp)
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 151, usage.PromptTokens)
	require.Greater(t, usage.CompletionTokens, 0)
	require.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
	require.NotNil(t, usage.BillingUsage)
	require.True(t, usage.BillingUsage.Estimated)
}

func TestGeminiStreamHandlerEmptyUsageMetadataBuildsEstimatedBillingUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	info := &relaycommon.RelayInfo{
		OriginModelName: "gemini-3-flash-preview",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-3-flash-preview",
		},
	}
	info.SetEstimatePromptTokens(20)

	streamBody := []byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"partial\"}]}}],\"usageMetadata\":{}}\n" + "data: [DONE]\n")
	resp := &http.Response{
		Body: io.NopCloser(bytes.NewReader(streamBody)),
	}

	usage, newAPIError := geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
		return true
	})
	require.Nil(t, newAPIError)
	require.NotNil(t, usage)
	require.Equal(t, 20, usage.PromptTokens)
	require.NotNil(t, usage.BillingUsage)
	require.True(t, usage.BillingUsage.Estimated)
	require.Equal(t, dto.BillingUsageSourceGeminiChat, usage.BillingUsage.Source)
	require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
	require.Equal(t, usage.PromptTokens, usage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
	require.Equal(t, usage.CompletionTokens, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
	require.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
}

// geminiInlineFrame is one stream frame carrying a single inlineData part.
func geminiInlineFrame(mimeType, data string) string {
	return `{"candidates":[{"content":{"role":"model","parts":[{"inlineData":{"mimeType":"` + mimeType + `","data":"` + data + `"}}]},"index":0}],"modelVersion":"gemini-3.8-flash-lite-tts"}`
}

// pcm100ms is 4800 bytes of base64 PCM: 100 ms of 16-bit mono audio at 24 kHz.
var pcm100ms = strings.Repeat("A", 6400)

// Without billable usageMetadata, inline output is estimated from the payload:
// 1400 tokens per image, and 25 tokens per second of PCM audio (the Gemini TTS
// rate) with the length taken from the PCM byte count. Audio whose length
// cannot be measured, and non-image media, add nothing. A relay that answered
// a text request with audio/l16 chunks must not bill each chunk as an image.
func TestGeminiStreamHandlerWithoutUsageMetadataEstimatesInlineOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	l16Chunk := geminiInlineFrame("audio/l16; rate=24000; channels=1", pcm100ms)
	for _, tc := range []struct {
		name                 string
		frames               []string
		wantCompletionTokens int
		wantAudioTokens      int
	}{
		{
			// 0.3 s of audio: ceil(0.3 * 25) = 8.
			name: "pcm audio chunks then in-stream error",
			frames: []string{
				l16Chunk,
				l16Chunk,
				l16Chunk,
				`{"error":{"code":504,"message":"context deadline exceeded","status":"DEADLINE_EXCEEDED"}}`,
			},
			wantCompletionTokens: 8,
			wantAudioTokens:      8,
		},
		{
			// 1 s of audio in the Gemini API's own mimeType form.
			name:                 "pcm audio with codec parameter",
			frames:               []string{geminiInlineFrame("audio/L16;codec=pcm;rate=24000", strings.Repeat(pcm100ms, 10))},
			wantCompletionTokens: 25,
			wantAudioTokens:      25,
		},
		{
			name:                 "audio without a measurable length",
			frames:               []string{geminiInlineFrame("audio/mpeg", pcm100ms), geminiInlineFrame("audio/l16; rate=1", pcm100ms)},
			wantCompletionTokens: 0,
		},
		{
			// One byte is not a whole 16-bit sample.
			name:                 "pcm audio with a partial sample",
			frames:               []string{geminiInlineFrame("audio/l16; rate=24000; channels=1", "AA==")},
			wantCompletionTokens: 0,
		},
		{
			// Invalid base64 is not audio, so its length bills nothing.
			name:                 "pcm audio with invalid base64",
			frames:               []string{geminiInlineFrame("audio/l16; rate=24000; channels=1", strings.Repeat("A!", 3200))},
			wantCompletionTokens: 0,
		},
		{
			name:                 "image chunks",
			frames:               []string{geminiInlineFrame("image/png", "iVBORw0KGgo="), geminiInlineFrame("image/png", "iVBORw0KGgo=")},
			wantCompletionTokens: 2 * 1400,
		},
		{
			// MIME types are case-insensitive (RFC 2045).
			name:                 "uppercase image mimeType",
			frames:               []string{geminiInlineFrame("IMAGE/PNG", "iVBORw0KGgo=")},
			wantCompletionTokens: 1400,
		},
		{
			// Payload-less image parts bill nothing.
			name:                 "image chunk without payload",
			frames:               []string{geminiInlineFrame("image/png", "")},
			wantCompletionTokens: 0,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			info := &relaycommon.RelayInfo{
				OriginModelName: "gemini-3.8-flash",
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gemini-3.8-flash",
				},
			}
			info.SetEstimatePromptTokens(20)

			var streamBody strings.Builder
			for _, frame := range tc.frames {
				streamBody.WriteString("data: " + frame + "\n")
			}
			resp := &http.Response{
				Body: io.NopCloser(strings.NewReader(streamBody.String())),
			}

			usage, newAPIError := geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
				return true
			})
			require.Nil(t, newAPIError)
			require.NotNil(t, usage)
			assert.Equal(t, tc.wantCompletionTokens, usage.CompletionTokens)
			assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
			require.NotNil(t, usage.BillingUsage)
			require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
			assert.Equal(t, usage.CompletionTokens, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
			// Tiered expressions price ao from the settled audio output detail.
			settled, ok := usage.BillingUsage.CanonicalUsage()
			require.True(t, ok)
			assert.Equal(t, tc.wantAudioTokens, settled.CompletionTokenDetails.AudioTokens)
		})
	}
}

// When upstream reports no completion tokens, with prompt-only usageMetadata or
// none at all, the stream and non-stream paths apply the same inline output
// estimate.
func TestGeminiHandlersWithoutCompletionUsageEstimateInlineOutput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	audioPart := dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: "audio/l16; rate=24000; channels=1", Data: pcm100ms}}
	imagePart := dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: "iVBORw0KGgo="}}

	for _, tc := range []struct {
		name                 string
		parts                []dto.GeminiPart
		wantCompletionTokens int
		wantAudioTokens      int
	}{
		{"audio", []dto.GeminiPart{audioPart, audioPart, audioPart}, 8, 8},
		{"image", []dto.GeminiPart{imagePart, imagePart}, 2 * 1400, 0},
	} {
		for _, metadata := range []struct {
			name                 string
			usageMetadata        dto.GeminiUsageMetadata
			wantPromptTokens     int
			overrideCompletion   int
			hasUpstreamUsageComp bool
		}{
			{"prompt-only usage", dto.GeminiUsageMetadata{PromptTokenCount: 151, TotalTokenCount: 151}, 151, 0, false},
			{"no usage", dto.GeminiUsageMetadata{}, 20, 0, false},
			{"upstream completion usage", dto.GeminiUsageMetadata{PromptTokenCount: 151, CandidatesTokenCount: 42, TotalTokenCount: 193}, 151, 42, true},
		} {
			payload := dto.GeminiChatResponse{
				Candidates: []dto.GeminiChatCandidate{
					{Content: dto.GeminiChatContent{Role: "model", Parts: tc.parts}},
				},
				UsageMetadata: metadata.usageMetadata,
			}
			body, err := common.Marshal(payload)
			require.NoError(t, err)

			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", tc.name, metadata.name, stream), func(t *testing.T) {
					c, _ := gin.CreateTestContext(httptest.NewRecorder())
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

					info := &relaycommon.RelayInfo{
						RelayFormat:     types.RelayFormatGemini,
						OriginModelName: "gemini-3.8-flash",
						ChannelMeta: &relaycommon.ChannelMeta{
							UpstreamModelName: "gemini-3.8-flash",
						},
					}
					info.SetEstimatePromptTokens(20)

					var usage *dto.Usage
					var newAPIError *types.NewAPIError
					if stream {
						resp := &http.Response{
							Body: io.NopCloser(strings.NewReader("data: " + string(body) + "\n" + "data: [DONE]\n")),
						}
						usage, newAPIError = geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool {
							return true
						})
					} else {
						resp := &http.Response{
							Body: io.NopCloser(bytes.NewReader(body)),
						}
						usage, newAPIError = GeminiChatHandler(c, info, resp)
					}
					require.Nil(t, newAPIError)
					require.NotNil(t, usage)
					wantCompletion := tc.wantCompletionTokens
					wantAudio := tc.wantAudioTokens
					if metadata.hasUpstreamUsageComp {
						wantCompletion = metadata.overrideCompletion
						wantAudio = 0
					}
					assert.Equal(t, metadata.wantPromptTokens, usage.PromptTokens)
					assert.Equal(t, wantCompletion, usage.CompletionTokens)
					assert.Equal(t, usage.PromptTokens+usage.CompletionTokens, usage.TotalTokens)
					require.NotNil(t, usage.BillingUsage)
					require.NotNil(t, usage.BillingUsage.GeminiUsageMetadata)
					assert.Equal(t, usage.CompletionTokens, usage.BillingUsage.GeminiUsageMetadata.CandidatesTokenCount)
					settled, ok := usage.BillingUsage.CanonicalUsage()
					require.True(t, ok)
					assert.Equal(t, wantAudio, settled.CompletionTokenDetails.AudioTokens)
				})
			}
		}
	}
}

// Prompt-only usageMetadata that already lists an AUDIO candidate detail
// without a candidate token count settles with the inline estimate once
// (replacing it for audio, or clearing it when only images were estimated).
func TestGeminiChatHandlerPromptOnlyUsageReplacesAudioCandidateDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)

	audioPart := dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: "audio/l16; rate=24000; channels=1", Data: pcm100ms}}
	imagePart := dto.GeminiPart{InlineData: &dto.GeminiInlineData{MimeType: "image/png", Data: "iVBORw0KGgo="}}

	for _, tc := range []struct {
		name                 string
		parts                []dto.GeminiPart
		wantCompletionTokens int
		wantAudioTokens      int
	}{
		{"audio replaces stale detail", []dto.GeminiPart{audioPart, audioPart, audioPart}, 8, 8},
		{"image clears stale audio detail", []dto.GeminiPart{imagePart}, 1400, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			info := &relaycommon.RelayInfo{
				RelayFormat:     types.RelayFormatGemini,
				OriginModelName: "gemini-3.8-flash",
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName: "gemini-3.8-flash",
				},
			}

			payload := dto.GeminiChatResponse{
				Candidates: []dto.GeminiChatCandidate{
					{Content: dto.GeminiChatContent{Role: "model", Parts: tc.parts}},
				},
				UsageMetadata: dto.GeminiUsageMetadata{
					PromptTokenCount:        151,
					TotalTokenCount:         151,
					CandidatesTokensDetails: []dto.GeminiPromptTokensDetails{{Modality: "audio", TokenCount: 5}},
				},
			}
			body, err := common.Marshal(payload)
			require.NoError(t, err)

			usage, newAPIError := GeminiChatHandler(c, info, &http.Response{Body: io.NopCloser(bytes.NewReader(body))})
			require.Nil(t, newAPIError)
			require.NotNil(t, usage)
			assert.Equal(t, tc.wantCompletionTokens, usage.CompletionTokens)
			assert.Equal(t, tc.wantAudioTokens, usage.CompletionTokenDetails.AudioTokens)
			require.NotNil(t, usage.BillingUsage)
			settled, ok := usage.BillingUsage.CanonicalUsage()
			require.True(t, ok)
			assert.Equal(t, tc.wantCompletionTokens, settled.CompletionTokens)
			assert.Equal(t, tc.wantAudioTokens, settled.CompletionTokenDetails.AudioTokens)
		})
	}
}

// Google Search grounding records the unique trimmed non-empty queries
// (webSearchQueries and imageSearchQueries of every candidate, and the queries
// of server-side search toolCall parts, across every stream frame) under
// google_search and one grounded prompt when any query exists; the tool price
// table decides which of the two a model pays for.
func TestGeminiHandlersCountGroundingQueries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})
	const text = `"content":{"role":"model","parts":[{"text":"ok"}]}`
	grounded := func(queries int) map[string]int {
		return map[string]int{dto.BuildInToolGoogleSearch: queries, relaycommon.GoogleSearchGroundedPromptTool: 1}
	}

	tests := []struct {
		name   string
		stream bool
		frames []string
		want   map[string]int
	}{
		{
			name:   "native non-stream",
			frames: []string{`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["Shanghai weather today","current weather in Shanghai"],"groundingChunks":[{"web":{"uri":"https://a.example"}}]}}]}`},
			want:   grounded(2),
		},
		{
			name:   "duplicates, whitespace and empty queries",
			frames: []string{`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["go release",""," go release ","   ","tokyo"]}}]}`},
			want:   grounded(2),
		},
		{
			name:   "union across candidates",
			frames: []string{`{"candidates":[{"index":0,` + text + `,"groundingMetadata":{"webSearchQueries":["q1","q2"]}},{"index":1,` + text + `,"groundingMetadata":{"webSearchQueries":["q2","q3"]}}]}`},
			want:   grounded(3),
		},
		{
			name:   "image queries count like web queries",
			frames: []string{`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["cat breeds","orange cat"],"imageSearchQueries":["orange tabby cat photo","orange cat"]}}]}`},
			want:   grounded(3),
		},
		{
			name:   "only empty queries",
			frames: []string{`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["","  "],"imageSearchQueries":[""]}}]}`},
			want:   map[string]int{},
		},
		{
			name:   "no grounding metadata",
			frames: []string{`{"candidates":[{` + text + `,"finishReason":"STOP"}]}`},
			want:   map[string]int{},
		},
		{
			name:   "stream union across frames",
			stream: true,
			frames: []string{
				`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["q1"]}}]}`,
				`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["q2","q1 "]}}]}`,
				`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["q3"]}}]}`,
			},
			want: grounded(3),
		},
		{
			name:   "stream repeats are not added up",
			stream: true,
			frames: []string{
				`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["q1","q2"]}}]}`,
				`{"candidates":[{` + text + `,"groundingMetadata":{"webSearchQueries":["q1","q2"]}}]}`,
			},
			want: grounded(2),
		},
		{
			// includeServerSideToolInvocations: searches come back as toolCall
			// parts and the response has no groundingMetadata.
			name: "server-side search tool calls",
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[` +
				`{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":{"queries":["go release","go release "," "]},"id":"c1"},"thoughtSignature":"c2ln"},` +
				`{"toolResponse":{"toolType":"GOOGLE_SEARCH_WEB","response":{"search_suggestions":"x"},"id":"c1"},"thoughtSignature":"c2ln"},` +
				`{"toolCall":{"toolType":"GOOGLE_SEARCH_IMAGE","args":{"queries":["gopher mascot"]},"id":"c2"}},` +
				`{"functionCall":{"name":"lookup","args":{}}}]}}]}`},
			want: grounded(2),
		},
		{
			name: "tool calls and grounding metadata share one query set",
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[` +
				`{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":{"queries":["q1","q2"]},"id":"c1"}}]},` +
				`"groundingMetadata":{"webSearchQueries":["q2","q3"]}}]}`},
			want: grounded(3),
		},
		{
			name: "other server-side tools are not searches",
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[` +
				`{"toolCall":{"toolType":"URL_CONTEXT","args":{"urls":["https://a.example"],"queries":["q1"]},"id":"c1"}},` +
				`{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":"q1","id":"c2"}},` +
				`{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","id":"c3"}},{"text":"ok"}]}}]}`},
			want: map[string]int{},
		},
		{
			name:   "stream tool calls across frames",
			stream: true,
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":{"queries":["q1"]},"id":"c1"}}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"toolCall":{"toolType":"GOOGLE_SEARCH_WEB","args":{"queries":["q1","q2"]},"id":"c2"}}]}}]}`,
			},
			want: grounded(2),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3.7-flash:generateContent", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gemini-3.7-flash",
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3.7-flash"},
			}
			var apiErr *types.NewAPIError
			if tt.stream {
				body := "data: " + strings.Join(tt.frames, "\ndata: ") + "\ndata: [DONE]\n"
				_, apiErr = geminiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))}, func(string, *dto.GeminiChatResponse) bool {
					return true
				})
			} else {
				_, apiErr = GeminiTextGenerationHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(tt.frames[0]))})
			}
			require.Nil(t, apiErr)
			counts := map[string]int{}
			if info.ResponsesUsageInfo != nil {
				for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
					counts[name] = tool.CallCount
				}
			}
			assert.Equal(t, tt.want, counts)
		})
	}
}

func TestGeminiHandlersSettleReturnedImageCount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() {
		constant.StreamingTimeout = oldStreamingTimeout
	})

	image := func(thought bool) dto.GeminiPart {
		return dto.GeminiPart{Thought: thought, InlineData: &dto.GeminiInlineData{MimeType: "image/jpeg", Data: "AAAA"}}
	}
	twoCandidates := dto.GeminiChatResponse{
		Candidates: []dto.GeminiChatCandidate{
			{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{image(true), image(false)}}},
			{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "caption"}, image(false)}}},
		},
		UsageMetadata: dto.GeminiUsageMetadata{PromptTokenCount: 15, CandidatesTokenCount: 2240, TotalTokenCount: 2255},
	}
	textOnly := dto.GeminiChatResponse{
		Candidates:    []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "no image"}}}}},
		UsageMetadata: dto.GeminiUsageMetadata{PromptTokenCount: 15, CandidatesTokenCount: 3, TotalTokenCount: 18},
	}

	cases := []struct {
		name            string
		stream          bool
		perImage        bool
		textOnlyRequest bool
		response        dto.GeminiChatResponse
		wantBilling     *int
	}{
		{name: "non-stream bills every delivered image", perImage: true, response: twoCandidates, wantBilling: new(2)},
		{name: "stream bills every delivered image", stream: true, perImage: true, response: twoCandidates, wantBilling: new(2)},
		{name: "text-only request keeps reserved quantity", perImage: true, textOnlyRequest: true, response: textOnly},
		{name: "token priced model is untouched", response: twoCandidates},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-3-pro-image:generateContent", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName: "gemini-3-pro-image",
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "gemini-3-pro-image"},
			}
			if tc.perImage {
				info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{EstimatedImageCount: new(1)}
			}
			if tc.textOnlyRequest {
				info.Request = &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{ResponseModalities: []string{"TEXT"}}}
			}
			body, err := common.Marshal(tc.response)
			require.NoError(t, err)

			var apiErr *types.NewAPIError
			if tc.stream {
				resp := &http.Response{Body: io.NopCloser(bytes.NewReader([]byte("data: " + string(body) + "\ndata: [DONE]\n")))}
				_, apiErr = geminiStreamHandler(c, info, resp, func(_ string, _ *dto.GeminiChatResponse) bool { return true })
			} else {
				_, apiErr = GeminiTextGenerationHandler(c, info, &http.Response{Body: io.NopCloser(bytes.NewReader(body))})
			}
			require.Nil(t, apiErr)
			assert.Equal(t, tc.wantBilling, info.BillingImageCount)
		})
	}
}

// 88API: image relays that answer with a fileData link get the image inlined,
// and an image request that still delivers no image fails without charge:
// retryable before anything was sent, a terminal stream error afterwards.
func TestGeminiImageResponsesInlineFileDataAndRequireAnImage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })

	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	imageServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/img.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	t.Cleanup(imageServer.Close)

	fetchSetting := system_setting.GetFetchSetting()
	previousFetch := *fetchSetting
	t.Cleanup(func() { *fetchSetting = previousFetch })
	if service.GetSSRFProtectedHTTPClient() == nil {
		service.InitHttpClient()
	}

	fileDataBody := `{"candidates":[{"content":{"role":"model","parts":[{"fileData":{"fileUri":"` + imageServer.URL + `/img.png","mimeType":"image/jpeg"}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":21,"candidatesTokenCount":1290,"totalTokenCount":1311}}`
	brokenLinkBody := strings.Replace(fileDataBody, "/img.png", "/missing.png", 1)
	textOnlyBody := `{"candidates":[{"content":{"role":"model","parts":[{"text":"here is your picture"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":21,"candidatesTokenCount":5,"totalTokenCount":26}}`
	blockedBody := `{"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"IMAGE_SAFETY"}],"usageMetadata":{"promptTokenCount":21,"totalTokenCount":21}}`
	inlinedPayload := base64.StdEncoding.EncodeToString(pngBytes)

	cases := []struct {
		name          string
		handler       string // native, native-stream, chat
		model         string // defaults to gemini-nano-banana-3
		body          string
		modalities    []string
		ssrf          bool
		wantErr       bool
		wantSkipRetry bool
		wantInlined   bool
	}{
		{name: "native fileData image is inlined", handler: "native", body: fileDataBody, wantInlined: true},
		{name: "native stream fileData image is inlined", handler: "native-stream", body: fileDataBody, wantInlined: true},
		{name: "chat fileData image is delivered", handler: "chat", body: fileDataBody},
		{name: "native text-only answer to image model fails retryably", handler: "native", body: textOnlyBody, wantErr: true},
		{name: "chat text-only answer to image model fails retryably", handler: "chat", body: textOnlyBody, wantErr: true},
		{name: "stream text-only answer ends with a non-retryable error", handler: "native-stream", body: textOnlyBody, wantErr: true, wantSkipRetry: true},
		{name: "undownloadable link counts as no image", handler: "native", body: brokenLinkBody, wantErr: true},
		{name: "private link is not fetched under SSRF protection", handler: "native", body: fileDataBody, ssrf: true, wantErr: true},
		{name: "explicit text-only request may answer text", handler: "native", body: textOnlyBody, modalities: []string{"TEXT"}},
		{name: "safety block passes through", handler: "native", body: blockedBody},
		{name: "image model asked for text and image needs an image", handler: "native", body: textOnlyBody, modalities: []string{"TEXT", "IMAGE"}, wantErr: true},
		{name: "text model asked for an image may answer text", handler: "native", model: "gemini-3.1-pro-preview", body: textOnlyBody, modalities: []string{"TEXT", "IMAGE"}},
		{name: "text model stream asked for an image may answer text", handler: "native-stream", model: "gemini-3.1-pro-preview", body: textOnlyBody, modalities: []string{"IMAGE"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetchSetting.EnableSSRFProtection = tc.ssrf
			fetchSetting.AllowPrivateIp = false

			modelName := tc.model
			if modelName == "" {
				modelName = "gemini-nano-banana-3"
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/"+modelName+":generateContent", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName:       modelName,
				RelayFormat:           types.RelayFormatGemini,
				ChannelMeta:           &relaycommon.ChannelMeta{UpstreamModelName: modelName},
				TieredBillingSnapshot: &billingexpr.BillingSnapshot{EstimatedImageCount: new(1)},
			}
			if tc.modalities != nil {
				info.Request = &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{ResponseModalities: tc.modalities}}
			}

			var apiErr *types.NewAPIError
			var streamed []string
			switch tc.handler {
			case "native":
				_, apiErr = GeminiTextGenerationHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))})
			case "native-stream":
				info.IsStream = true
				resp := &http.Response{Body: io.NopCloser(strings.NewReader(`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"drawing"}]}}]}` + "\ndata: " + tc.body + "\n"))}
				_, apiErr = geminiStreamHandler(c, info, resp, func(data string, _ *dto.GeminiChatResponse) bool {
					streamed = append(streamed, data)
					info.SendResponseCount++
					return true
				})
			case "chat":
				info.RelayFormat = types.RelayFormatOpenAI
				_, apiErr = GeminiChatHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))})
			}

			if tc.wantErr {
				require.NotNil(t, apiErr)
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
				assert.Equal(t, tc.wantSkipRetry, types.IsSkipRetryError(apiErr))
				if tc.handler != "native-stream" {
					assert.Empty(t, recorder.Body.String(), "nothing may reach the client before a retry")
				}
				return
			}
			require.Nil(t, apiErr)
			if !tc.wantInlined {
				return
			}
			delivered := recorder.Body.String()
			if tc.handler == "native-stream" {
				delivered = strings.Join(streamed, "\n")
			}
			assert.NotContains(t, delivered, "fileData")
			assert.Contains(t, delivered, `"inlineData":{"mimeType":"image/png","data":"`+inlinedPayload+`"}`)
			assert.Equal(t, new(1), info.BillingImageCount)
		})
	}
}

// 88API: a Gemini stream the upstream cut off without output or usage is not
// charged, and neither is an image request without an image on the Responses
// API, whose handler used to turn that failure into a billed response.failed.
func TestGeminiStreamCutOffWithoutOutput(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() { constant.StreamingTimeout = oldStreamingTimeout })

	const empty = `{"candidates":[{"content":{"role":"model","parts":[]}}]}`
	type streamHandler func(*gin.Context, *relaycommon.RelayInfo, *http.Response) (*dto.Usage, *types.NewAPIError)
	for _, tc := range []struct {
		name      string
		handler   streamHandler
		format    types.RelayFormat
		model     string
		frames    []string
		wantErr   bool
		skipRetry bool
	}{
		{name: "chat without frames", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, wantErr: true},
		{name: "chat with an empty candidate", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, frames: []string{empty}, wantErr: true},
		{name: "native with an empty candidate", handler: GeminiTextGenerationStreamHandler, format: types.RelayFormatGemini, frames: []string{empty}, wantErr: true, skipRetry: true},
		{name: "responses without frames", handler: GeminiResponsesStreamHandler, format: types.RelayFormatOpenAIResponses, wantErr: true},
		{name: "responses image model answering text", handler: GeminiResponsesStreamHandler, format: types.RelayFormatOpenAIResponses, model: "gemini-nano-banana-3",
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[{"text":"here is your picture"}]},"finishReason":"STOP"}]}`}, wantErr: true, skipRetry: true},
		{name: "chat with a thought", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, frames: []string{`{"candidates":[{"content":{"role":"model","parts":[{"text":"Think","thought":true}]}}]}`}},
		{name: "chat with a tool call", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, frames: []string{`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{}}}]}}]}`}},
		{name: "chat with usage", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, frames: []string{`{"candidates":[],"usageMetadata":{"promptTokenCount":50,"totalTokenCount":50}}`}},
		{name: "chat blocked prompt", handler: GeminiChatStreamHandler, format: types.RelayFormatOpenAI, frames: []string{`{"promptFeedback":{"blockReason":"SAFETY"}}`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			model := tc.model
			if model == "" {
				model = "gemini-3.7-flash"
			}
			info := &relaycommon.RelayInfo{
				OriginModelName: model,
				RelayFormat:     tc.format,
				IsStream:        true,
				DisablePing:     true,
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: model},
			}
			info.SetEstimatePromptTokens(50)
			var body strings.Builder
			for _, frame := range tc.frames {
				body.WriteString("data: " + frame + "\n\n")
			}

			usage, apiErr := tc.handler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))})
			if !tc.wantErr {
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Equal(t, 50, usage.PromptTokens)
				return
			}
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
			assert.Equal(t, tc.skipRetry, types.IsSkipRetryError(apiErr))
			if !tc.skipRetry {
				assert.Empty(t, recorder.Body.String(), "nothing may reach the client before a retry")
			}
		})
	}
}

// 88API: some upstreams hold the response headers until the whole answer is
// ready. A client that gave up in the meantime used to make the gateway drop
// the finished answer, usage included, and settle at zero without a trace.
func TestGeminiStreamAfterClientLeft(t *testing.T) {
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	oldStreamingTimeout, oldReadLimit, oldOptionMap := constant.StreamingTimeout, clientLeftReadLimit, common.OptionMap
	constant.StreamingTimeout = 300
	common.OptionMap = map[string]string{setting.ClientLeftUsageChannelIDsKey: "[350]"}
	t.Cleanup(func() {
		constant.StreamingTimeout, clientLeftReadLimit, common.OptionMap = oldStreamingTimeout, oldReadLimit, oldOptionMap
	})

	toolCall := `data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"write","args":{"content":"` +
		strings.Repeat("x", 1<<20) + `"}}}]}}],"usageMetadata":{"promptTokenCount":170000,"totalTokenCount":170000}}` + "\n\n"
	finish := `data: {"candidates":[{"content":{"role":"model","parts":[]},"finishReason":"CONTINUATION"}],` +
		`"usageMetadata":{"promptTokenCount":170000,"cachedContentTokenCount":40000,"candidatesTokenCount":60000,"thoughtsTokenCount":5536,"totalTokenCount":235536}}` + "\n\n"
	for _, tc := range []struct {
		name       string
		channelID  int
		clientLeft bool
		body       string
		neverEnds  bool
		billed     int
		recorded   *relaycommon.ClientLeftUsage
		completion int
	}{
		{name: "listed channel", channelID: 350, clientLeft: true, body: toolCall + finish, recorded: &relaycommon.ClientLeftUsage{}, completion: 65536},
		{name: "listed channel without usage", channelID: 350, clientLeft: true, recorded: &relaycommon.ClientLeftUsage{}},
		{name: "listed channel that never finishes", channelID: 350, clientLeft: true, body: finish, neverEnds: true,
			recorded: &relaycommon.ClientLeftUsage{ReadLimitReached: true}, completion: 65536},
		{name: "other channel", channelID: 9, clientLeft: true, body: toolCall + finish},
		{name: "client still connected", channelID: 350, body: toolCall + finish, billed: 65536},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.clientLeft {
				cancel()
			}
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
			info := &relaycommon.RelayInfo{
				OriginModelName:   "gemini-4-neon",
				RelayFormat:       types.RelayFormatClaude,
				IsStream:          true,
				DisablePing:       true,
				ChannelMeta:       &relaycommon.ChannelMeta{ChannelId: tc.channelID, UpstreamModelName: "gemini-4-neon"},
				ClaudeConvertInfo: &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone},
			}
			reader, writer := io.Pipe()
			go func() {
				_, _ = io.WriteString(writer, tc.body)
				if !tc.neverEnds {
					_ = writer.Close()
				}
			}()
			clientLeftReadLimit = oldReadLimit
			if tc.neverEnds {
				clientLeftReadLimit = 50 * time.Millisecond
			}

			usage, apiErr := GeminiChatStreamHandler(c, info, &http.Response{Body: reader})
			require.Nil(t, apiErr)
			assert.Equal(t, tc.billed, usage.CompletionTokens)
			if !tc.clientLeft {
				assert.Nil(t, info.ClientLeftUsage)
				return
			}
			assert.Zero(t, usage.PromptTokens)
			assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason)
			assert.NotContains(t, recorder.Body.String(), "tool_use", "nothing is delivered to a client that left")
			if tc.recorded == nil {
				assert.Nil(t, info.ClientLeftUsage)
				return
			}
			require.NotNil(t, info.ClientLeftUsage)
			assert.Equal(t, tc.recorded.ReadLimitReached, info.ClientLeftUsage.ReadLimitReached)
			if tc.completion == 0 {
				assert.Nil(t, info.ClientLeftUsage.Usage)
				return
			}
			require.NotNil(t, info.ClientLeftUsage.Usage)
			assert.Equal(t, 170000, info.ClientLeftUsage.Usage.PromptTokens)
			assert.Equal(t, 40000, info.ClientLeftUsage.Usage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, tc.completion, info.ClientLeftUsage.Usage.CompletionTokens)
		})
	}
}
