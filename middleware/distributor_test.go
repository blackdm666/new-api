package middleware

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelMatchesExpectedTaskPluginUsesGenericChannelSetting(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "generic-alpha"})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "generic-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, ""))
}

func TestChannelMatchesExpectedTaskPluginUsesPinnedLegacyIndex(t *testing.T) {
	registry := jsplugin.NewRegistry()
	alpha, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)
	pinnedGeneration := registry.Generation()

	require.NoError(t, registry.Unregister("legacy-alpha"))
	_, err = registry.Register(distributorTaskPluginSource("legacy-beta", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: pinnedGeneration,
		Plugin:     alpha,
	})
	channel := &model.Channel{Type: constant.ChannelTypeKling}

	assert.True(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "legacy-beta"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
}

func TestChannelMatchesExpectedTaskPluginRejectsUnindexedLegacyChannel(t *testing.T) {
	registry := jsplugin.NewRegistry()
	plugin, err := registry.Register(distributorTaskPluginSource("legacy-alpha", constant.ChannelTypeKling), jsplugin.Options{})
	require.NoError(t, err)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{
		Generation: registry.Generation(),
		Plugin:     plugin,
	})

	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "legacy-alpha"))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: 0}, "legacy-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeJimeng}, ""))
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeKling}, "legacy-alpha"))

	c.Set("expected_task_plugin_key", "legacy-alpha")
	setupErr := SetupContextForSelectedChannel(c, &model.Channel{Type: constant.ChannelTypeJimeng}, "task-model")
	require.NotNil(t, setupErr)
	assert.Contains(t, setupErr.Error(), "does not match")
}

func TestSharedEndpointRebindsToSelectedLegacyProvider(t *testing.T) {
	registry := jsplugin.NewRegistry()
	_, err := registry.Register(distributorEndpointPluginSource("gemini-shared", constant.ChannelTypeGemini), jsplugin.Options{})
	require.NoError(t, err)
	_, err = registry.Register(distributorEndpointPluginSource("vertex-shared", constant.ChannelTypeVertexAi), jsplugin.Options{})
	require.NoError(t, err)
	candidates := registry.Generation().LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)

	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: registry.Generation(), Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
		Generation: registry.Generation(),
		Plugin:     candidates[0].Plugin,
		Protocol:   candidates[0].Protocol,
		Operation:  candidates[0].Operation,
		Model:      "task-model",
		Candidates: candidates,
	})
	c.Set("expected_task_plugin_key", candidates[0].Plugin.Meta.Key)

	geminiChannel := &model.Channel{Id: 1, Type: constant.ChannelTypeGemini}
	vertexChannel := &model.Channel{Id: 2, Type: constant.ChannelTypeVertexAi}
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, candidates[0].Plugin.Meta.Key))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, vertexChannel, candidates[0].Plugin.Meta.Key))
	assert.False(t, channelMatchesExpectedTaskPlugin(c, &model.Channel{Type: constant.ChannelTypeKling}, candidates[0].Plugin.Meta.Key))

	require.Nil(t, SetupContextForSelectedChannel(c, vertexChannel, "task-model"))
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	require.True(t, exists)
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	require.True(t, ok)
	assert.Equal(t, "vertex-shared", pinned.Plugin.Meta.Key)
	assert.Equal(t, "vertex-shared", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "vertex-shared", c.GetString("task_plugin_key"))
	assert.True(t, channelMatchesExpectedTaskPlugin(c, geminiChannel, "vertex-shared"), "a retry may select another declared provider")
}

func distributorTaskPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: ["task-model"],
  fetchMode: "per_task",
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
`, key, key, channelType)
}

func distributorEndpointPluginSource(key string, channelType int) string {
	return fmt.Sprintf(`
export const meta = {
  apiVersion: 1,
  key: %q,
  name: %q,
  version: "1.0.0",
  author: {name: "Test"},
  channelTypes: [%d],
  models: ["task-model"],
  fetchMode: "per_task",
  protocols: [{name: "openai_responses", supports: ["stream", "sync", "background"]}],
};
export function buildSubmitRequest() { return {}; }
export function parseSubmitResponse() { return {taskId: "task"}; }
export function buildQueryRequest() { return {}; }
export function parseTaskResult() { return {status: "SUCCESS"}; }
export const protocols = {openai_responses: {
  decodeRequest: function(ctx) { return {kind: "submit", model: "task-model", requestBody: ctx.body.value}; },
  renderEvents: function() { return {events: [], state: null, done: false}; },
  renderFinal: function() { return {output: []}; },
}};
`, key, key, channelType)
}

func TestTokenModelLimitAllowsLegacyAliasAndModifierVariant(t *testing.T) {
	aliasOnly := map[string]bool{"claude-3-7-sonnet-thinking": true}
	assert.True(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet-thinking"))
	assert.False(t, TokenModelLimitAllows(aliasOnly, "claude-3-7-sonnet"))

	baseOnly := map[string]bool{"claude-3-7-sonnet": true}
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet@thinking:on"))
	assert.True(t, TokenModelLimitAllows(baseOnly, "claude-3-7-sonnet-thinking"))

	wildcard := map[string]bool{"gemini-2.5-flash-thinking-*": true}
	assert.True(t, TokenModelLimitAllows(wildcard, "gemini-2.5-flash-thinking-8192"))
}

// /v1/tools/search and /v1/tools/fetch always route and bill by the DeepSeek
// routing names. A model named in the body is ignored: a chat model there
// would price the call at zero tokens.
func TestGetModelRequestAssignsDeepSeekToolRoutingNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct{ path, body, want string }{
		{"/v1/tools/search", `{"query":"deepseek","count":3}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/"}`, constant.DeepSeekFetchModel},
		{"/v1/tools/search", `{"query":"deepseek","model":"deepseek-flash"}`, constant.DeepSeekSearchModel},
		{"/v1/tools/fetch", `{"url":"https://example.com/","model":"deepseek-v4-pro"}`, constant.DeepSeekFetchModel},
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		c.Request.Header.Set("Content-Type", "application/json")
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		require.NoError(t, err, tc.body)
		assert.True(t, shouldSelectChannel, tc.body)
		assert.Equal(t, tc.want, modelRequest.Model, tc.body)
	}
}

func TestTokenModelLimitAllowsExemptAtNameByFullName(t *testing.T) {
	settings := model_setting.GetGlobalSettings()
	original := append([]string(nil), settings.ThinkingModelBlacklist...)
	t.Cleanup(func() { settings.ThinkingModelBlacklist = original })
	settings.ThinkingModelBlacklist = append(original, "re:.*@sha256:.*")

	fullOnly := map[string]bool{"opaque@sha256:deadbeef": true}
	assert.True(t, TokenModelLimitAllows(fullOnly, "opaque@sha256:deadbeef"))

	baseOnly := map[string]bool{"opaque": true}
	assert.False(t, TokenModelLimitAllows(baseOnly, "opaque@sha256:deadbeef"))
}

func TestDistributeHidesTaskPluginDetailsButLogsDiagnostics(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCacheEnabled })

	const group = "private-plugin-error-test-group"
	// The group lists the model, but its only channel is disabled: the 503
	// stays, unlike a group that does not list the model at all.
	previousDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Ability{}))
	require.NoError(t, database.Create(&model.Ability{Group: group, Model: "task-model", ChannelId: 1, Enabled: false}).Error)
	model.DB = database
	t.Cleanup(func() { model.DB = previousDB })
	for _, locale := range []struct{ language, message string }{
		{"en", "No available channel for model task-model under group " + group + ": the model is claimed by a task plugin, which has no enabled channel serving it (distributor)"},
		{"zh-CN", "分组 " + group + " 下模型 task-model 无可用渠道：该模型由任务插件认领，但当前没有启用的渠道可服务此模型（distributor）"},
		{"zh-TW", "分組 " + group + " 下模型 task-model 無可用管道：該模型由任務插件認領，但目前沒有啟用的管道可服務此模型（distributor）"},
	} {
		for _, providerCount := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/%d_providers", locale.language, providerCount), func(t *testing.T) {
				registry := jsplugin.NewRegistry()
				keys := []string{"private-provider-alpha", "private-provider-beta"}[:providerCount]
				for index, key := range keys {
					_, err := registry.Register(distributorEndpointPluginSource(key, constant.ChannelTypeKling+index), jsplugin.Options{})
					require.NoError(t, err)
				}
				generation := registry.Generation()
				candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
				require.Len(t, candidates, providerCount)

				var logs bytes.Buffer
				common.LogWriterMu.Lock()
				previousWriter := gin.DefaultErrorWriter
				gin.DefaultErrorWriter = &logs
				common.LogWriterMu.Unlock()
				t.Cleanup(func() {
					common.LogWriterMu.Lock()
					gin.DefaultErrorWriter = previousWriter
					common.LogWriterMu.Unlock()
				})

				router := gin.New()
				router.POST("/v1/responses", RequestId(), func(c *gin.Context) {
					common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
					c.Set("resolved_task_model", "task-model")
					c.Set("expected_task_plugin_key", keys[0])
					c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
					if providerCount > 1 {
						c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{
							Generation: generation, Plugin: candidates[0].Plugin,
							Protocol: candidates[0].Protocol, Operation: candidates[0].Operation,
							Model: "task-model", Candidates: candidates,
						})
					}
				}, Distribute(), func(c *gin.Context) {
					t.Error("unavailable requests must stop before the relay handler")
					c.Status(http.StatusNoContent)
				})
				request := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				request.Header.Set("Accept-Language", locale.language)
				recorder := httptest.NewRecorder()
				router.ServeHTTP(recorder, request)

				require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
				requestID := recorder.Header().Get(common.RequestIdKey)
				require.NotEmpty(t, requestID)
				assert.JSONEq(t, fmt.Sprintf(`{"error":{"message":%q,"type":"new_api_error","code":"model_not_found"}}`,
					locale.message+" (request id: "+requestID+")"), recorder.Body.String())
				assert.NotContains(t, recorder.Body.String(), "disable or override")
				for _, key := range keys {
					assert.NotContains(t, recorder.Body.String(), key)
					assert.Contains(t, logs.String(), key)
				}
				assert.Contains(t, logs.String(), requestID)
				assert.Contains(t, logs.String(), `group="`+group+`"`)
				assert.Contains(t, logs.String(), `model="task-model"`)
				assert.Contains(t, logs.String(), "reason=no_eligible_channel")
			})
		}
	}
}

func TestNoAvailableChannelMessageWithoutPlugin(t *testing.T) {
	require.NoError(t, i18n.Init())
	plain, _ := gin.CreateTestContext(nil)
	plain.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	plain.Request.Header.Set("Accept-Language", "en")
	generic := noAvailableChannelMessage(plain, "default", "gpt-4o")
	assert.NotContains(t, generic, "task plugin")
	assert.Contains(t, generic, "gpt-4o")
}

func TestSharedEndpointRebindsToSelectedType61Plugin(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	c, _ := gin.CreateTestContext(nil)
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: candidates[0].Plugin})
	c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: candidates[0].Plugin, Protocol: candidates[0].Protocol, Operation: candidates[0].Operation, Model: "task-model", Candidates: candidates})
	c.Set("expected_task_plugin_key", "alpha")
	channel := &model.Channel{Id: 2, Type: constant.ChannelTypeTaskPlugin}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "unrelated"})
	assert.False(t, channelMatchesExpectedTaskPlugin(c, channel, "alpha"))
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "beta"})
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"))
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

func TestChannelMatchesExpectedTaskPluginUsesNewAPIExtensions(t *testing.T) {
	channel := &model.Channel{Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskPluginKey: "single", TaskExtendPluginKeys: []string{"ext-alpha", "ext-beta"}})

	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-alpha"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, "single"), "the single key stays valid on a New API channel")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, channel, "ext-gamma"))
	assert.True(t, channelMatchesExpectedTaskPlugin(nil, channel, ""), "requests without a pinned plugin still use the gateway")
	assert.False(t, channelMatchesExpectedTaskPlugin(nil, &model.Channel{Type: constant.ChannelTypeNewAPI}, "ext-alpha"))
}

func TestSharedEndpointRebindsToBoundNewAPIExtension(t *testing.T) {
	registry := jsplugin.NewRegistry()
	for _, key := range []string{"alpha", "beta"} {
		source := strings.Replace(distributorEndpointPluginSource(key, 0), "channelTypes: [0],", "", 1)
		_, err := registry.Register(source, jsplugin.Options{})
		require.NoError(t, err)
	}
	generation := registry.Generation()
	candidates := generation.LookupEndpointCandidates("POST", "/v1/responses", "task-model")
	require.Len(t, candidates, 2)
	pin := func(expected string) *gin.Context {
		pinned := candidates[0]
		if candidates[1].Plugin.Meta.Key == expected {
			pinned = candidates[1]
		}
		c, _ := gin.CreateTestContext(nil)
		c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: pinned.Plugin})
		c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Generation: generation, Plugin: pinned.Plugin, Protocol: pinned.Protocol, Operation: pinned.Operation, Model: "task-model", Candidates: candidates})
		c.Set("expected_task_plugin_key", expected)
		return c
	}

	channel := &model.Channel{Id: 3, Type: constant.ChannelTypeNewAPI}
	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"unrelated"}})
	assert.False(t, channelMatchesExpectedTaskPlugin(pin("alpha"), channel, "alpha"))

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"beta"}})
	c := pin("alpha")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "beta", c.GetString("task_plugin_key"), "the only bound candidate executes")
	assert.Equal(t, "beta", c.GetString("expected_task_plugin_key"))
	assert.Equal(t, "beta", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)

	channel.SetSetting(dto.ChannelSettings{TaskExtendPluginKeys: []string{"alpha", "beta"}})
	c = pin("beta")
	require.Nil(t, SetupContextForSelectedChannel(c, channel, "task-model"))
	assert.Equal(t, "alpha", c.GetString("task_plugin_key"), "the first bound candidate executes regardless of the earlier pin")
	assert.Equal(t, "alpha", c.MustGet(jsplugin.ContextKeyPinnedEndpoint).(jsplugin.PinnedEndpoint).Plugin.Meta.Key)
}

const videoEndpointGuardPlugin = `
export const meta = {apiVersion:1,key:"video-guard",name:"Video Guard",version:"1.0.0",author:{name:"Test"},models:["guard-video","guard-mixed"],fetchMode:"per_task",
  protocols:["openai_video",{name:"openai_image",models:["guard-mixed"]}]};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/videos"};}
export function parseSubmitResponse(){return {taskId:"vendor"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
export function listArtifacts(){return [{key:"video",type:"video",mimeType:"video/mp4"}];}
export function buildContentRequest(){return {url:"https://provider.example/video.mp4",method:"GET"};}
export const protocols = {
  openai_video: {
    decodeRequest: function(ctx) { return {kind:"submit", model: ctx.model, requestBody: ctx.body.value}; },
    render: function() { return {}; },
  },
  openai_image: {
    decodeRequest: function(ctx) { return {kind:"submit", model: ctx.model, requestBody: ctx.body.value}; },
    render: function() { return {data: []}; },
  },
};
`

func TestDistributeRejectsVideoModelsOnTextAndImageEndpoints(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousCacheEnabled })
	previousDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Ability{}, &model.Channel{}))
	model.DB = database
	t.Cleanup(func() { model.DB = previousDB })
	// A sales name mapped onto a declared video model is a video model too.
	mapping := `{"guard-alias":"guard-video"}`
	aliasChannel := &model.Channel{Id: 91, Type: constant.ChannelTypeTaskPlugin, Status: common.ChannelStatusEnabled, Models: "guard-alias", ModelMapping: &mapping}
	aliasChannel.SetSetting(dto.ChannelSettings{TaskPluginKey: "video-guard"})
	require.NoError(t, database.Create(aliasChannel).Error)
	_, err = jsplugin.DefaultRegistry.Register(videoEndpointGuardPlugin, jsplugin.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = jsplugin.DefaultRegistry.Unregister("video-guard") })

	router := gin.New()
	router.POST("/*path", RequestId(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		if c.GetHeader("X-Test-Plugin-Endpoint") != "" {
			c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Model: "guard-video"})
		}
	}, Distribute(), func(c *gin.Context) {
		t.Error("requests without a channel must stop before the relay handler")
		c.Status(http.StatusNoContent)
	})

	const zhMessage = "guard-video 是视频生成模型，不能用对话、Responses、Messages 或生图接口调用。请改用 POST /v1/videos 提交视频任务，再用 GET /v1/videos/{任务 ID} 查询结果，说明见 https://88api.ai/zh/docs/api/video/video-api-standard/"
	for _, tc := range []struct {
		name, path, body, language, pluginEndpoint string
		rejected                                   bool
		message                                    string
	}{
		{name: "chat", path: "/v1/chat/completions", body: `{"model":"guard-video"}`, language: "zh-CN", rejected: true, message: zhMessage},
		{name: "messages", path: "/v1/messages", body: `{"model":"guard-video"}`, language: "zh-CN", rejected: true, message: zhMessage},
		{name: "responses", path: "/v1/responses", body: `{"model":"guard-video"}`, language: "zh-CN", rejected: true, message: zhMessage},
		{name: "image generation", path: "/v1/images/generations", body: `{"model":"guard-video"}`, language: "zh-CN", rejected: true, message: zhMessage},
		{name: "gemini native", path: "/v1beta/models/guard-video:generateContent", body: `{}`, language: "zh-CN", rejected: true, message: zhMessage},
		{name: "english", path: "/v1/chat/completions", body: `{"model":"guard-video"}`, language: "en", rejected: true,
			message: "guard-video is a video generation model and cannot be called through the chat, Responses, Messages or image endpoints. Submit a video task with POST /v1/videos, then poll GET /v1/videos/{task_id} for the result. Guide: https://88api.ai/en/docs/api/video/video-api-standard/"},
		{name: "mapped alias", path: "/v1/chat/completions", body: `{"model":"guard-alias"}`, language: "en", rejected: true},
		{name: "built-in video family", path: "/v1/chat/completions", body: `{"model":"veo-3.1-fast"}`, language: "en", rejected: true},
		{name: "video endpoint", path: "/v1/videos", body: `{"model":"guard-video"}`, language: "en"},
		{name: "endpoint served by a plugin", path: "/v1/responses", body: `{"model":"guard-video"}`, language: "en", pluginEndpoint: "1"},
		{name: "model with an image protocol", path: "/v1/chat/completions", body: `{"model":"guard-mixed"}`, language: "en"},
		{name: "chat model", path: "/v1/chat/completions", body: `{"model":"gpt-4o"}`, language: "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept-Language", tc.language)
			if tc.pluginEndpoint != "" {
				request.Header.Set("X-Test-Plugin-Endpoint", tc.pluginEndpoint)
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			if !tc.rejected {
				// The empty group then answers from channel selection.
				assert.Contains(t, recorder.Body.String(), `"code":"model_not_in_group"`)
				return
			}
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"video_model_wrong_endpoint"`)
			if tc.message != "" {
				requestID := recorder.Header().Get(common.RequestIdKey)
				assert.JSONEq(t, fmt.Sprintf(`{"error":{"message":%q,"type":"new_api_error","code":"video_model_wrong_endpoint"}}`,
					tc.message+" (request id: "+requestID+")"), recorder.Body.String())
			}
		})
	}
}

func TestDistributeRejectsEndpointsOutsideDeclaredImageEndpoints(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	previousDB := model.DB
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, database.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Model{}, &model.Vendor{}))
	model.DB = database
	t.Cleanup(func() {
		model.DB = previousDB
		model.InvalidatePricingCache()
		common.MemoryCacheEnabled = previousCacheEnabled
	})
	require.NoError(t, database.Create(&model.Channel{Id: 92, Type: constant.ChannelTypeOpenAI, Key: "key-92", Status: common.ChannelStatusEnabled, Name: "image-guard"}).Error)
	for _, metadata := range []model.Model{
		{ModelName: "guard-image-chat", Endpoints: `{"image-generation":{"path":"/v1/images/generations","method":"POST"},"openai":{"path":"/v1/chat/completions","method":"POST"}}`},
		{ModelName: "guard-image-only", Endpoints: `["image-generation"]`},
		{ModelName: "guard-image-responses", Endpoints: `["image-generation","openai-response"]`},
		{ModelName: "guard-text-responses", Endpoints: `["openai","openai-response"]`},
		{ModelName: "guard-gemini-image", Endpoints: `["gemini","openai"]`},
		{ModelName: "guard-text", Endpoints: `["openai"]`},
		{ModelName: "guard-undeclared"},
	} {
		metadata.NameRule = model.NameRuleExact
		metadata.Status = 1
		require.NoError(t, database.Create(&metadata).Error)
		// The abilities live in another group, so requests that pass the guard
		// end in channel selection for the empty default group.
		require.NoError(t, database.Create(&model.Ability{Group: "image-guard", Model: metadata.ModelName, ChannelId: 92, Enabled: true}).Error)
	}
	model.InvalidatePricingCache()

	router := gin.New()
	router.POST("/*path", RequestId(), func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, "default")
		if c.GetHeader("X-Test-Plugin-Endpoint") != "" {
			c.Set(jsplugin.ContextKeyPinnedEndpoint, jsplugin.PinnedEndpoint{Model: "guard-gemini-image"})
		}
	}, Distribute(), func(c *gin.Context) {
		t.Error("requests without a channel must stop before the relay handler")
		c.Status(http.StatusNoContent)
	})

	const imageModelCode, imagesEndpointCode = "image_model_wrong_endpoint", "images_endpoint_not_supported"
	for _, tc := range []struct {
		name, path, model, language, pluginEndpoint, tools string
		code                                               string
		message                                            string
	}{
		{name: "responses on chat-capable image model", code: imageModelCode, path: "/v1/responses", model: "guard-image-chat", language: "zh-CN",
			message: "guard-image-chat 是生图模型，不能在 Codex 等客户端里当对话模型用，Responses 接口出不了图，本次请求没有扣费。生图请用 88API 生图插件或网页工作台；自己写代码请改用：POST /v1/images/generations, POST /v1/images/edits, POST /v1/chat/completions"},
		{name: "responses declared on image model", code: imageModelCode, path: "/v1/responses", model: "guard-image-responses", language: "zh-CN",
			message: "guard-image-responses 是生图模型，不能在 Codex 等客户端里当对话模型用，Responses 接口出不了图，本次请求没有扣费。生图请用 88API 生图插件或网页工作台；自己写代码请改用：POST /v1/images/generations, POST /v1/images/edits"},
		{name: "responses compact on image model", code: imageModelCode, path: "/v1/responses/compact", model: "guard-image-responses", language: "en"},
		{name: "messages on image model declared for responses", code: imageModelCode, path: "/v1/messages", model: "guard-image-responses", language: "en",
			message: "guard-image-responses is an image generation model and does not support /v1/messages. Use one of: POST /v1/images/generations, POST /v1/images/edits"},
		{name: "playground responses", code: imageModelCode, path: "/pg/responses", model: "guard-image-chat", language: "en",
			message: "guard-image-chat is an image generation model and cannot be used as the chat model in clients such as Codex. The Responses API does not return images for it, and this request was not charged. Generate images with the 88API image plugin or the web workspace, or call: POST /v1/images/generations, POST /v1/images/edits, POST /v1/chat/completions"},
		{name: "messages", code: imageModelCode, path: "/v1/messages", model: "guard-image-only", language: "en",
			message: "guard-image-only is an image generation model and does not support /v1/messages. Use one of: POST /v1/images/generations, POST /v1/images/edits"},
		{name: "chat on images-only model", code: imageModelCode, path: "/v1/chat/completions", model: "guard-image-only", language: "en"},
		{name: "gemini native on images-only model", code: imageModelCode, path: "/v1beta/models/guard-image-only:generateContent", model: "guard-image-only", language: "en"},
		{name: "images on gemini image model", code: imagesEndpointCode, path: "/v1/images/generations", model: "guard-gemini-image", language: "zh-CN",
			message: "guard-gemini-image 不支持 OpenAI 生图接口 /v1/images/generations。请改用：POST /v1/chat/completions, POST /v1beta/models/guard-gemini-image:generateContent"},
		{name: "playground image edits on text model", code: imagesEndpointCode, path: "/pg/images/edits", model: "guard-text", language: "en",
			message: "guard-text does not support the OpenAI Images endpoint /v1/images/edits. Use one of: POST /v1/chat/completions"},
		{name: "declared chat endpoint", path: "/v1/chat/completions", model: "guard-image-chat", language: "en"},
		{name: "image endpoint", path: "/v1/images/generations", model: "guard-image-only", language: "en"},
		{name: "image edits endpoint", path: "/v1/images/edits", model: "guard-image-chat", language: "en"},
		{name: "gemini image model on gemini native", path: "/v1beta/models/guard-gemini-image:generateContent", model: "guard-gemini-image", language: "en"},
		{name: "images endpoint served by a plugin", path: "/v1/images/generations", model: "guard-gemini-image", language: "en", pluginEndpoint: "1"},
		{name: "chat model with the image tool on responses", path: "/v1/responses", model: "guard-text-responses", language: "en", tools: `,"tools":[{"type":"image_generation"}]`},
		{name: "text model declared on chat only", path: "/v1/responses", model: "guard-text", language: "en"},
		{name: "responses without declared endpoints", path: "/v1/responses", model: "guard-undeclared", language: "en"},
		{name: "images without declared endpoints", path: "/v1/images/generations", model: "guard-undeclared", language: "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(`{"model":"`+tc.model+`","prompt":"cat"`+tc.tools+`}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept-Language", tc.language)
			if tc.pluginEndpoint != "" {
				request.Header.Set("X-Test-Plugin-Endpoint", tc.pluginEndpoint)
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			if tc.code == "" {
				assert.Contains(t, recorder.Body.String(), `"code":"model_not_in_group"`)
				return
			}
			require.Equal(t, http.StatusBadRequest, recorder.Code)
			assert.Contains(t, recorder.Body.String(), `"code":"`+tc.code+`"`)
			if tc.message != "" {
				requestID := recorder.Header().Get(common.RequestIdKey)
				assert.JSONEq(t, fmt.Sprintf(`{"error":{"message":%q,"type":"new_api_error","code":%q}}`,
					tc.message+" (request id: "+requestID+")", tc.code), recorder.Body.String())
			}
		})
	}
}
