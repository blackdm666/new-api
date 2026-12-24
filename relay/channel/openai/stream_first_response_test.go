package openai

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHasOpenAIStreamOutput(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		data string
		want bool
	}{
		{
			name: "role and empty content keepalive chunk",
			data: `{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000005,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			want: false,
		},
		{
			name: "role only chunk",
			data: `{"id":"chatcmpl-1","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant"}}]}`,
			want: false,
		},
		{
			name: "null content and empty tool calls",
			data: `{"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":null,"tool_calls":[]},"finish_reason":null}]}`,
			want: false,
		},
		{
			name: "usage only chunk with empty choices",
			data: `{"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
			want: false,
		},
		{
			name: "zero output content filter terminal chunk",
			data: `{"choices":[{"index":0,"delta":{"content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
			want: false,
		},
		{
			name: "legacy completions empty text",
			data: `{"choices":[{"index":0,"text":"","finish_reason":null}]}`,
			want: false,
		},
		{
			name: "inline error object",
			data: `{"error":{"message":"upstream failed","type":"server_error"}}`,
			want: false,
		},
		{
			name: "non-json payload",
			data: `not-json`,
			want: false,
		},
		{
			name: "text content token",
			data: `{"choices":[{"index":0,"delta":{"content":"Hello"}}]}`,
			want: true,
		},
		{
			name: "whitespace content token",
			data: `{"choices":[{"index":0,"delta":{"content":" "}}]}`,
			want: true,
		},
		{
			name: "reasoning_content token",
			data: `{"choices":[{"index":0,"delta":{"reasoning_content":"The"}}]}`,
			want: true,
		},
		{
			name: "reasoning alias token",
			data: `{"choices":[{"index":0,"delta":{"reasoning":"Step 1"}}]}`,
			want: true,
		},
		{
			name: "reasoning_details array",
			data: `{"choices":[{"index":0,"delta":{"reasoning_details":[{"type":"reasoning.text","text":"step"}]}}]}`,
			want: true,
		},
		{
			name: "refusal token",
			data: `{"choices":[{"index":0,"delta":{"refusal":"I cannot help with that."}}]}`,
			want: true,
		},
		{
			name: "tool_calls chunk",
			data: `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]}}]}`,
			want: true,
		},
		{
			name: "legacy function_call chunk",
			data: `{"choices":[{"index":0,"delta":{"function_call":{"name":"get_weather","arguments":""}}}]}`,
			want: true,
		},
		{
			name: "audio chunk",
			data: `{"choices":[{"index":0,"delta":{"audio":{"id":"audio_1","data":"//uQ"}}}]}`,
			want: true,
		},
		{
			name: "annotations chunk",
			data: `{"choices":[{"index":0,"delta":{"annotations":[{"type":"url_citation"}]}}]}`,
			want: true,
		},
		{
			name: "multimodal content array",
			data: `{"choices":[{"index":0,"delta":{"content":[{"type":"text","text":"Hi"}]}}]}`,
			want: true,
		},
		{
			name: "legacy completions non-empty text",
			data: `{"choices":[{"index":0,"text":"Hello"}]}`,
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, HasOpenAIStreamOutput(tt.data))
		})
	}
}

func TestOaiStreamHandler_FirstResponseTimeSkipsEmptyChunks(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000005,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"\"},\"finish_reason\":null}]}\n\n")
		time.Sleep(80 * time.Millisecond)
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"Think\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n")
		_, _ = fmt.Fprint(pw, "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":10,\"total_tokens\":110}}\n\n")
		_, _ = fmt.Fprint(pw, "data: [DONE]\n\n")
	}()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	stream := true
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: &stream}, nil)
	require.NoError(t, err)
	info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
	info.DisablePing = true

	usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: pr})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 100, usage.PromptTokens)
	assert.Equal(t, 10, usage.CompletionTokens)
	assert.True(t, info.HasSendResponse())
	assert.GreaterOrEqual(t, info.FirstResponseTime.Sub(info.StartTime), 70*time.Millisecond)
	assert.Contains(t, recorder.Body.String(), `"reasoning_content":"Think"`)
	assert.Contains(t, recorder.Body.String(), `"content":"Hello"`)
}

func TestOaiStreamHandler_ZeroOutputDoesNotSetFirstResponseTime(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","created":1700000005,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-2","object":"chat.completion.chunk","created":1700000000,"model":"gpt-4o-mini","choices":[{"index":0,"delta":{"content":""},"finish_reason":"content_filter"}],"usage":{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100}}`,
		`data: [DONE]`,
		``,
	}, "\n\n")

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	stream := true
	info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o-mini", Stream: &stream}, nil)
	require.NoError(t, err)
	info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o-mini"}
	info.DisablePing = true

	usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body))})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Equal(t, 0, usage.CompletionTokens)
	assert.False(t, info.HasSendResponse())
}

// A stream the upstream cut off before any output and without usage fails
// without charge, and so does one where upstream rejects the request itself
// after output without metering it; everything else that delivered output,
// reported usage, finished, or was stopped by the client or a safety refusal
// settles as before.
func TestOaiStreamHandlerCutOffWithoutOutput(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const role = `{"id":"chatcmpl-1","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`
	const hello = `{"choices":[{"index":0,"delta":{"content":"Hello"}}]}`
	const world = `{"choices":[{"index":0,"delta":{"content":"World"}}]}`
	const rejection = `{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"too long"}}`
	concurrencyError := `{"error":{"type":"rate_limit_error","message":"Concurrency limit exceeded for account"}}`
	for _, tc := range []struct {
		name       string
		frames     []string
		format     types.RelayFormat
		clientGone bool
		wantStatus int // 0 settles normally
		wantCode   types.ErrorCode
		skipRetry  bool
		wantPrompt int      // prompt tokens settled on; 0 means the local estimate
		wantSent   []string // output the client must have received before the failure
	}{
		{name: "nothing at all", wantStatus: http.StatusBadGateway, wantCode: types.ErrorCodeEmptyResponse},
		{name: "done without output", frames: []string{role, "[DONE]"}, wantStatus: http.StatusBadGateway, wantCode: types.ErrorCodeEmptyResponse},
		{name: "role chunk then eof", frames: []string{role}, wantStatus: http.StatusBadGateway, wantCode: types.ErrorCodeEmptyResponse},
		{name: "claude client", frames: []string{role}, format: types.RelayFormatClaude, wantStatus: http.StatusBadGateway, wantCode: types.ErrorCodeEmptyResponse},
		{name: "chunk already sent", frames: []string{role, role}, wantStatus: http.StatusBadGateway, wantCode: types.ErrorCodeEmptyResponse, skipRetry: true},
		{name: "upstream error frame", frames: []string{role, concurrencyError, role}, wantStatus: http.StatusBadGateway, wantCode: "unknown_error"},
		{name: "invalid request error frame", frames: []string{rejection}, wantStatus: http.StatusBadRequest, wantCode: "context_length_exceeded"},
		{name: "rejected after held-back output", frames: []string{hello, rejection, "[DONE]"}, wantStatus: http.StatusBadRequest, wantCode: "context_length_exceeded"},
		{name: "rejected after output sent", frames: []string{hello, world, rejection, "[DONE]"}, wantStatus: http.StatusBadRequest, wantCode: "context_length_exceeded", skipRetry: true, wantSent: []string{"Hello", "World"}},
		{name: "claude client rejected after output sent", frames: []string{hello, world, rejection}, format: types.RelayFormatClaude, wantStatus: http.StatusBadRequest, wantCode: "context_length_exceeded", skipRetry: true, wantSent: []string{"Hello", "World"}},
		{name: "rejected after metered output", frames: []string{`{"choices":[{"index":0,"delta":{"content":"Hello"}}],"usage":{"prompt_tokens":40,"completion_tokens":2,"total_tokens":42}}`, rejection}, wantPrompt: 40},
		{name: "safety refusal after output", frames: []string{hello, `{"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"blocked"}}`}},
		{name: "safety error frame", frames: []string{`{"error":{"type":"invalid_request_error","code":"content_policy_violation","message":"blocked"}}`}},
		{name: "content filter", frames: []string{`{"choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`}},
		{name: "finished empty reply", frames: []string{role, `{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`}},
		{name: "reasoning only", frames: []string{role, `{"choices":[{"index":0,"delta":{"reasoning_content":"Think"}}]}`}},
		{name: "tool call only", frames: []string{role, `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"lookup","arguments":""}}]}}]}`}},
		{name: "error after output", frames: []string{hello, concurrencyError}},
		{name: "usage without output", frames: []string{role, `{"choices":[],"usage":{"prompt_tokens":50,"completion_tokens":0,"total_tokens":50}}`}},
		{name: "client gone", frames: []string{role}, clientGone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
			if tc.clientGone {
				cancel()
			}
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-4o", Stream: new(true)}, nil)
			require.NoError(t, err)
			info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}
			info.DisablePing = true
			info.SetEstimatePromptTokens(50)
			if tc.format != "" {
				info.RelayFormat = tc.format
				info.EnsureClaudeConvertInfo()
			}
			var body strings.Builder
			for _, frame := range tc.frames {
				body.WriteString("data: " + frame + "\n\n")
			}

			usage, apiErr := OaiStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))})
			if tc.wantStatus == 0 {
				require.Nil(t, apiErr)
				require.NotNil(t, usage)
				assert.Equal(t, cmp.Or(tc.wantPrompt, 50), usage.PromptTokens)
				return
			}
			require.NotNil(t, apiErr)
			assert.Nil(t, usage)
			assert.Equal(t, tc.wantStatus, apiErr.StatusCode)
			assert.Equal(t, tc.wantCode, apiErr.GetErrorCode())
			assert.Equal(t, tc.skipRetry, types.IsSkipRetryError(apiErr))
			if !tc.skipRetry {
				assert.Empty(t, recorder.Body.String(), "nothing may reach the client before a retry")
			}
			for _, sent := range tc.wantSent {
				assert.Contains(t, recorder.Body.String(), sent)
			}
		})
	}
}
