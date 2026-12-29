package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A failed attempt must not decide how the next one answers: the client gets
// the mode it asked for, whatever content type the failed upstream used.
func TestRetryKeepsClientStreamMode(t *testing.T) {
	require.NoError(t, i18n.Init())
	service.InitHttpClient()
	const (
		modelName  = "gemini-retry-stream"
		sse        = "text/event-stream"
		rejected   = `{"error":{"message":"insufficient quota","type":"new_api_error","code":"insufficient_user_quota"}}`
		reply      = `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":3,"candidatesTokenCount":1,"totalTokenCount":4}}`
		chatBody   = `{"model":"` + modelName + `","messages":[{"role":"user","content":"hi"}]}`
		streamBody = `{"model":"` + modelName + `","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		claudeBody = `{"model":"` + modelName + `","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`
		nativePath = "/v1beta/models/" + modelName + ":generateContent"
		nativeBody = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	)
	type upstreamReply struct {
		status            int
		contentType, body string
	}
	streamReply := upstreamReply{http.StatusOK, sse, "data: " + reply + "\n\n"}
	geminiReply := upstreamReply{} // SSE or JSON, whichever the gateway asks for
	rejectedAsStream := upstreamReply{http.StatusForbidden, sse, rejected}

	for _, tc := range []struct {
		name, path, body string
		forceStream      bool // force_upstream_stream on the first channel
		replies          []upstreamReply
		wantStream       bool
		textPath         string // where the answer sits in a JSON response
	}{
		{name: "chat", path: "/v1/chat/completions", body: chatBody, forceStream: true, replies: []upstreamReply{rejectedAsStream, geminiReply}, textPath: "choices.0.message.content"},
		{name: "native gemini", path: nativePath, body: nativeBody, forceStream: true, replies: []upstreamReply{rejectedAsStream, geminiReply}, textPath: "candidates.0.content.parts.0.text"},
		{name: "claude", path: "/v1/messages", body: claudeBody, forceStream: true, replies: []upstreamReply{rejectedAsStream, geminiReply}, textPath: "content.0.text"},
		{name: "stream cut off before any output", path: "/v1/chat/completions", body: chatBody, replies: []upstreamReply{{http.StatusOK, sse, "data: [DONE]\n\n"}, geminiReply}, textPath: "choices.0.message.content"},
		{name: "streaming client", path: "/v1/chat/completions", body: streamBody, replies: []upstreamReply{rejectedAsStream, geminiReply}, wantStream: true},
		{name: "upstream only streams", path: "/v1/chat/completions", body: chatBody, replies: []upstreamReply{streamReply}, wantStream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user, token := setupResponsesWSRequestTest(t)
			previousRetries, previousLogs, previousCount, previousTimeout := common.RetryTimes, common.LogConsumeEnabled, constant.CountToken, constant.StreamingTimeout
			common.RetryTimes, common.LogConsumeEnabled, constant.CountToken, constant.StreamingTimeout = 1, true, false, 30
			saved := map[string]string{}
			require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
				if key == "billing_setting.billing_mode" || key == "billing_setting.billing_expr" || key == "group_ratio_setting.group_ratio" {
					saved[key] = value
				}
				return nil
			}))
			t.Cleanup(func() {
				common.RetryTimes, common.LogConsumeEnabled, constant.CountToken, constant.StreamingTimeout = previousRetries, previousLogs, previousCount, previousTimeout
				require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
			})
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode":    `{"` + modelName + `":"tiered_expr"}`,
				"billing_setting.billing_expr":    `{"` + modelName + `":"tier(\"request\", fixed(0.002))"}`,
				"group_ratio_setting.group_ratio": `{"default":1}`,
			}))
			require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}))
			require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
			require.NoError(t, model.DB.Model(user).Updates(map[string]any{"quota": 100000, "setting": `{"billing_preference":"wallet_only"}`}).Error)
			require.NoError(t, model.DB.Model(token).Update("remain_quota", 100000).Error)

			var mu sync.Mutex
			var upstreamURLs []string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				upstreamURLs = append(upstreamURLs, r.URL.String())
				answer := tc.replies[min(len(upstreamURLs), len(tc.replies))-1]
				mu.Unlock()
				if answer == geminiReply {
					answer = upstreamReply{http.StatusOK, "application/json", reply}
					if strings.Contains(r.URL.Path, ":streamGenerateContent") {
						answer = streamReply
					}
				}
				w.Header().Set("Content-Type", answer.contentType)
				w.WriteHeader(answer.status)
				_, _ = io.WriteString(w, answer.body)
			}))
			defer upstream.Close()
			for index, priority := range []int64{10, 0} {
				channel := &model.Channel{Name: "retry-stream", Key: "test-only", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeGemini,
					Group: "default", Models: modelName, BaseURL: &upstream.URL, Priority: &priority, AutoBan: common.GetPointer(0)}
				channel.SetSetting(dto.ChannelSettings{ForceUpstreamStream: tc.forceStream && index == 0})
				require.NoError(t, model.DB.Create(channel).Error)
				require.NoError(t, channel.AddAbilities(model.DB))
			}

			engine := gin.New()
			engine.Use(middleware.TokenAuth(), middleware.Distribute())
			engine.POST("/v1/chat/completions", func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
			engine.POST("/v1/messages", func(c *gin.Context) { Relay(c, types.RelayFormatClaude) })
			engine.POST("/v1beta/models/*path", func(c *gin.Context) { Relay(c, types.RelayFormatGemini) })
			gateway := httptest.NewServer(engine)
			defer gateway.Close()
			request, err := http.NewRequest(http.MethodPost, gateway.URL+tc.path, strings.NewReader(tc.body))
			require.NoError(t, err)
			request.Header.Set("Authorization", "Bearer sk-"+token.Key)
			request.Header.Set("Content-Type", "application/json")
			response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
			require.NoError(t, err)
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.NoError(t, response.Body.Close())

			require.Equal(t, http.StatusOK, response.StatusCode, string(body))
			mu.Lock()
			defer mu.Unlock()
			require.Len(t, upstreamURLs, len(tc.replies))
			if tc.wantStream {
				assert.Equal(t, sse, response.Header.Get("Content-Type"))
				assert.Contains(t, string(body), "data: ")
				assert.Contains(t, string(body), "hello")
			} else {
				assert.Contains(t, response.Header.Get("Content-Type"), "application/json")
				assert.Empty(t, response.Header.Get("X-Accel-Buffering"))
				require.True(t, gjson.ValidBytes(body), string(body))
				assert.Equal(t, "hello", gjson.GetBytes(body, tc.textPath).Str, string(body))
				assert.Contains(t, upstreamURLs[1], ":generateContent", "the retry asks the next upstream for a plain response")
			}
			gateway.Close() // settlement may finish after the client has the response
			var logs []model.Log
			require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, tc.wantStream, logs[0].IsStream)
		})
	}
}
