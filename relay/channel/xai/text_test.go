package xai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestXAIStreamHandlerCutOffWithoutOutput(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const role = `data: {"id":"1","model":"grok","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}` + "\n\n"
	for _, tc := range []struct {
		name, body         string
		wantErr, skipRetry bool
	}{
		{name: "nothing at all", wantErr: true},
		{name: "role chunk only", body: role, wantErr: true, skipRetry: true},
		{name: "reasoning", body: role + `data: {"choices":[{"index":0,"delta":{"reasoning_content":"Think"}}]}` + "\n\n"},
		{name: "content filter", body: role + `data: {"choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}` + "\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, DisablePing: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok"}}
			info.SetEstimatePromptTokens(50)

			usage, apiErr := xAIStreamHandler(c, info, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))})
			if !tc.wantErr {
				require.Nil(t, apiErr)
				assert.Equal(t, 50, usage.PromptTokens)
				return
			}
			require.NotNil(t, apiErr)
			assert.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
			assert.Equal(t, tc.skipRetry, types.IsSkipRetryError(apiErr))
		})
	}
}
