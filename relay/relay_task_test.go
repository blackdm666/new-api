package relay

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRetiredNativeVideoTasksRemainReadable(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	t.Setenv("TASK_MEDIA_PUBLIC_ENABLED", "true")
	t.Setenv("TASK_MEDIA_PUBLIC_BASE_URL", "https://assets.88api.ai/media")
	for _, tc := range []struct {
		platform string
		status   model.TaskStatus
		owner    int
		ok       bool
	}{
		{"61", model.TaskStatusSuccess, 7, true},
		{"62", model.TaskStatusSuccess, 7, true},
		{"62", model.TaskStatusFailure, 7, true},
		{"62", model.TaskStatusInProgress, 7, false},
		{"missing-plugin", model.TaskStatusSuccess, 7, false},
		{"62", model.TaskStatusSuccess, 8, false},
	} {
		t.Run(fmt.Sprintf("%s-%s-owner%d", tc.platform, tc.status, tc.owner), func(t *testing.T) {
			require.Nil(t, GetTaskAdaptor(constant.TaskPlatform(tc.platform)))
			task := &model.Task{TaskID: "task_retired", UserId: 7, ChannelId: 99, Platform: constant.TaskPlatform(tc.platform), Status: tc.status, Action: constant.TaskActionTextToVideo, Progress: "100%", FinishTime: 20,
				Data:        []byte(`{"id":"upstream-task-1","url":"https://bucket.provider-cdn.example/v.mp4"}`),
				PrivateData: model.TaskPrivateData{Execution: &model.TaskExecutionSnapshot{}, ResultStorageKind: "s3", ResultStorageKey: "task-videos/2026/09/" + strings.Repeat("a", 64) + ".mp4", ResultMimeType: "video/mp4"}}
			require.NoError(t, db.Create(task).Error)
			t.Cleanup(func() { db.Delete(task) })
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set("id", tc.owner)
			c.Set("task_id", task.TaskID)
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/videos/"+task.TaskID, nil)
			body, taskErr := videoFetchByIDRespBodyBuilder(c)
			if !tc.ok {
				require.NotNil(t, taskErr)
				return
			}
			require.Nil(t, taskErr)
			var result map[string]any
			require.NoError(t, common.Unmarshal(body, &result))
			assert.Equal(t, task.TaskID, result["id"])
			if tc.status == model.TaskStatusSuccess {
				assert.Equal(t, "https://assets.88api.ai/media/"+task.PrivateData.ResultStorageKey, result["url"])
			}
			assert.Equal(t, int64(20), task.FinishTime)

			// The generic task API returns the deliverable, never the upstream snapshot.
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/video/generations/"+task.TaskID, nil)
			body, taskErr = videoFetchByIDRespBodyBuilder(c)
			require.Nil(t, taskErr)
			var generic struct {
				Data map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(body, &generic))
			assert.Equal(t, task.TaskID, generic.Data["task_id"])
			assert.Nil(t, generic.Data["data"])
			assert.NotContains(t, string(body), "upstream-task-1")

		})
	}
}

func setupRelayChannelDB(t *testing.T) *gorm.DB {
	t.Helper()
	previousDB := model.DB
	previousType := common.MainDatabaseType()
	previousCache := common.MemoryCacheEnabled
	database, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := database.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, database.AutoMigrate(&model.Channel{}))
	model.DB = database
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		model.DB = previousDB
		common.SetMainDatabaseType(previousType)
		common.MemoryCacheEnabled = previousCache
		require.NoError(t, sqlDB.Close())
	})
	return database
}

func TestRealtimeFetchRefundsTaskItFindsFailed(t *testing.T) {
	database := setupRelayChannelDB(t)
	require.NoError(t, database.AutoMigrate(&model.Task{}, &model.User{}, &model.Log{}))
	previousLogDB := model.LOG_DB
	previousFactory := service.GetTaskAdaptorFunc
	previousRedis := common.RedisEnabled
	model.LOG_DB = database
	common.RedisEnabled = false
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		if adaptor := GetTaskAdaptor(platform); adaptor != nil {
			return adaptor
		}
		return nil
	}
	t.Cleanup(func() {
		model.LOG_DB = previousLogDB
		service.GetTaskAdaptorFunc = previousFactory
		common.RedisEnabled = previousRedis
	})
	service.InitHttpClient()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"name":"operations/task-1","done":true,"error":{"code":3,"message":"blocked by safety"}}`))
	}))
	t.Cleanup(server.Close)
	channel := &model.Channel{Name: "realtime-refund", Type: constant.ChannelTypeGemini, Key: "channel-key", BaseURL: &server.URL}
	require.NoError(t, database.Create(channel).Error)
	require.NoError(t, database.Create(&model.User{Id: 7, Username: "realtime-owner", Quota: 100}).Error)
	task := &model.Task{
		TaskID: "public-task", Platform: constant.TaskPlatform(strconv.Itoa(constant.ChannelTypeGemini)),
		UserId: 7, ChannelId: channel.Id, Quota: 1000,
		Status: model.TaskStatusInProgress, Progress: "50%",
		PrivateData: model.TaskPrivateData{
			Key: "channel-key", UpstreamTaskID: base64.RawURLEncoding.EncodeToString([]byte("operations/task-1")),
		},
	}
	require.NoError(t, database.Create(task).Error)

	tryRealtimeFetch(context.Background(), task, true)

	var stored model.Task
	require.NoError(t, database.First(&stored, task.ID).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), stored.Status)
	assert.Equal(t, "blocked by safety", stored.FailReason)
	assert.Zero(t, stored.Quota, "the failed task is refunded")
	var user model.User
	require.NoError(t, database.First(&user, 7).Error)
	assert.Equal(t, 1100, user.Quota)
}

func TestApplyChannelPinPreservesOriginTasksAndRetryMode(t *testing.T) {
	database := setupRelayChannelDB(t)
	channel := &model.Channel{Name: "origin-channel", Key: "sk-test", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeDoubaoVideo}
	require.NoError(t, database.Create(channel).Error)
	originTask := &model.Task{
		TaskID: "task-lock", ChannelId: channel.Id, Action: "text_to_video", Status: model.TaskStatusSuccess,
		PrivateData: model.TaskPrivateData{UpstreamTaskID: "upstream-task-lock"},
		Data:        []byte(`{"id":"upstream-task-lock"}`),
	}

	for _, tc := range []struct {
		name     string
		tokenPin bool
		apply    func(*gin.Context, *relaycommon.RelayInfo) *dto.TaskError
	}{
		{name: "origin affinity", apply: ApplyOriginTaskAffinity},
		{name: "same channel retry", apply: ApplyChannelPin},
		{name: "token pin suppresses channel lock", tokenPin: true, apply: ApplyChannelPin},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			common.SetContextKey(c, constant.ContextKeyOriginTasks, []*model.Task{originTask})
			constraints := service.GetChannelConstraints(c)
			constraints.AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceOriginTask, Rank: dto.PinRankOriginTask, RetryMode: dto.PinRetrySameChannel})
			if tc.tokenPin {
				constraints.AddPin(dto.ChannelPin{ChannelId: channel.Id, Source: dto.PinSourceToken, Rank: dto.PinRankToken, RetryMode: dto.PinRetrySingleAttempt})
			}
			info := &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
			require.Nil(t, tc.apply(c, info))
			if tc.tokenPin {
				assert.Nil(t, info.LockedChannel)
			} else {
				locked, ok := info.LockedChannel.(*model.Channel)
				require.True(t, ok)
				require.NotNil(t, locked)
				assert.Equal(t, channel.Id, locked.Id)
			}
			require.Len(t, info.OriginTasks, 1)
			assert.Equal(t, "task-lock", info.OriginTasks[0].TaskID)
			assert.Equal(t, "upstream-task-lock", info.OriginTasks[0].UpstreamTaskID)
			assert.Equal(t, "text_to_video", info.OriginTasks[0].Action)
			assert.Equal(t, string(model.TaskStatusSuccess), info.OriginTasks[0].Status)
			assert.Equal(t, []byte(originTask.Data), info.OriginTasks[0].Data)
		})
	}
}

func TestTaskModel2DtoNormalizesLegacyAction(t *testing.T) {
	task := &model.Task{Action: "firstTailGenerate"}

	dtoTask := TaskModel2Dto(task)

	assert.Equal(t, constant.TaskActionFirstTailToVideo, dtoTask.Action)
	assert.Equal(t, "firstTailGenerate", task.Action)
}

const mappingOrderSubmitPlugin = `
export const meta = {apiVersion:1,key:"maporder",name:"Map Order",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel, model: ctx.model}, action:"text_to_video"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

const mappingOrderRewritePlugin = `
export const meta = {apiVersion:1,key:"maporder-rw",name:"Map Order RW",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel}, rewriteModel:"rewritten"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

func pinMappingOrderPlugin(t *testing.T, c *gin.Context, source string) {
	t.Helper()
	plugin, err := pluginruntime.NewRegistry().Register(source, pluginruntime.Options{})
	require.NoError(t, err)
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
}

func newTaskSubmitContext(t *testing.T, originalModel, mapping string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	require.NoError(t, i18n.Init())
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/videos", nil)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, originalModel)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://provider.example")
	if mapping != "" {
		c.Set("model_mapping", mapping)
	}
	c.Set("task_request", map[string]any{"prompt": "p"})
	return c, &relaycommon.RelayInfo{TaskRelayInfo: &relaycommon.TaskRelayInfo{}}
}

func TestRelayTaskSubmitMapsBeforeValidateWhenOriginSet(t *testing.T) {
	const mapping = `{"alias-model":"mid-model","mid-model":"declared-model"}`

	c, info := newTaskSubmitContext(t, "alias-model", mapping)
	pinMappingOrderPlugin(t, c, mappingOrderSubmitPlugin)
	info.OriginModelName = "alias-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, taskModelPriceErrorMessage, taskErr.Message)
	assert.Equal(t, "alias-model", info.OriginModelName)
	assert.Equal(t, "declared-model", info.UpstreamModelName)
	assert.True(t, info.IsModelMapped)
}

func TestRelayTaskSubmitDeclaredNameWithoutMappingIsUnchanged(t *testing.T) {
	c, info := newTaskSubmitContext(t, "declared-model", "")
	pinMappingOrderPlugin(t, c, mappingOrderSubmitPlugin)
	info.OriginModelName = "declared-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, "declared-model", info.OriginModelName)
	assert.Equal(t, "declared-model", info.UpstreamModelName)
	assert.False(t, info.IsModelMapped)
}

func TestRelayTaskSubmitDoesNotApplyMappingTwice(t *testing.T) {
	c, info := newTaskSubmitContext(t, "alias-model", `{"alias-model":"declared-model"}`)
	pinMappingOrderPlugin(t, c, mappingOrderRewritePlugin)
	info.OriginModelName = "alias-model"

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, "rewritten", info.UpstreamModelName, "late mapping would overwrite rewriteModel with the chain tail")
	assert.Equal(t, "alias-model", info.OriginModelName)
}

func TestRelayTaskSubmitEmptyOriginKeepsLateMapping(t *testing.T) {
	plugin, err := pluginruntime.NewRegistry().Register(mappingOrderSubmitPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	synthesized := service.CoverTaskActionToModelName(constant.TaskPlatform(plugin.Meta.Key), "text_to_video")
	c, info := newTaskSubmitContext(t, "pre-validate-upstream",
		`{"pre-validate-upstream":"should-not-apply-early","`+synthesized+`":"legacy-tail"}`)
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
	info.OriginModelName = ""

	_, taskErr := RelayTaskSubmit(c, info)
	require.NotNil(t, taskErr)
	assert.Equal(t, "model_price_error", taskErr.Code)
	assert.Equal(t, synthesized, info.OriginModelName)
	assert.Equal(t, "legacy-tail", info.UpstreamModelName)
	assert.True(t, info.IsModelMapped)
}

const billingFallbackPlugin = `
export const meta = {apiVersion:1,key:"bill-fallback",name:"Bill Fallback",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) {
  return {url: ctx.baseUrl+"/submit", method:"POST", body:{upstreamModel: ctx.upstreamModel, model: ctx.model}, action:"text_to_video"};
}
export function parseSubmitResponse(){return {taskId:"1"};}
export function buildQueryRequest(){return {url:"https://provider.example"};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`

func saveBillingConfig(t *testing.T) {
	t.Helper()
	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})
}

func TestRelayTaskSubmitAliasBillingIdentityAndExprFallback(t *testing.T) {
	const mapping = `{"alias-model":"declared-model"}`
	const aliasExpr = `tier("alias", 2)`
	const tailExpr = `tier("tail", 3)`
	const legacyExpr = `tier("legacy", u("old_units") * 2)`

	tests := []struct {
		name       string
		modes      map[string]string
		exprs      map[string]string
		wantTiered bool
		wantExpr   string
		source     string
	}{
		{
			name:       "alias own tiered wins",
			modes:      map[string]string{"alias-model": "tiered_expr", "declared-model": "tiered_expr"},
			exprs:      map[string]string{"alias-model": aliasExpr, "declared-model": tailExpr},
			wantTiered: true,
			wantExpr:   aliasExpr,
		},
		{
			name:       "fallback uses tail expr",
			modes:      map[string]string{"declared-model": "tiered_expr"},
			exprs:      map[string]string{"declared-model": tailExpr},
			wantTiered: true,
			wantExpr:   tailExpr,
		},
		{
			name:       "stored expression keeps running after schema narrows",
			modes:      map[string]string{"declared-model": "tiered_expr"},
			exprs:      map[string]string{"declared-model": legacyExpr},
			wantTiered: true,
			wantExpr:   legacyExpr,
			source: strings.Replace(billingFallbackPlugin, `fetchMode:"per_task"`, `fetchMode:"per_task", usageSchema:{old_units:{type:"number",unit:"count"}}, usageProfiles:[{models:["declared-model"],schema:{seconds:{type:"number",unit:"second"}}}]`, 1) + `
export function extractUsage(){return {old_units:2};}
`,
		},
		{
			name:       "neither tiered uses ordinary pricing",
			wantTiered: false,
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			saveBillingConfig(t)
			if len(testCase.modes) > 0 {
				modeJSON, marshalErr := common.Marshal(testCase.modes)
				require.NoError(t, marshalErr)
				exprJSON, marshalErr := common.Marshal(testCase.exprs)
				require.NoError(t, marshalErr)
				require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
					"billing_setting.billing_mode": string(modeJSON),
					"billing_setting.billing_expr": string(exprJSON),
				}))
				if testCase.wantExpr == aliasExpr {
					require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("alias-model"))
				} else {
					require.Equal(t, billing_setting.BillingModeRatio, billing_setting.GetBillingMode("alias-model"))
					require.Equal(t, billing_setting.BillingModeTieredExpr, billing_setting.GetBillingMode("declared-model"))
				}
			}

			c, info := newTaskSubmitContext(t, "alias-model", mapping)
			c.Set("group", "default")
			info.UserGroup = "default"
			info.UsingGroup = "default"
			source := testCase.source
			if source == "" {
				source = billingFallbackPlugin
			}
			pinMappingOrderPlugin(t, c, source)
			info.OriginModelName = "alias-model"

			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr)
			assert.Equal(t, "alias-model", info.OriginModelName)
			assert.Equal(t, "declared-model", info.UpstreamModelName)
			assert.True(t, info.IsModelMapped)

			task := model.InitTask(constant.TaskPlatform("bill-fallback"), info)
			assert.Equal(t, "alias-model", task.Properties.OriginModelName)
			assert.Equal(t, "declared-model", task.Properties.UpstreamModelName)

			if testCase.wantTiered {
				require.NotNil(t, info.TieredBillingSnapshot, "submission error: %+v", taskErr)
				assert.Equal(t, "alias-model", info.TieredBillingSnapshot.ModelName)
				assert.Equal(t, testCase.wantExpr, info.TieredBillingSnapshot.ExprString)
				assert.Equal(t, billingexpr.ExprHashString(testCase.wantExpr), info.TieredBillingSnapshot.ExprHash)
				assert.NotEqual(t, "model_price_error", taskErr.Code)
				if testCase.wantExpr == legacyExpr {
					assert.Equal(t, 4*common.QuotaPerUnit, info.TieredBillingSnapshot.EstimatedQuotaBeforeGroup)
				}
			} else {
				assert.Nil(t, info.TieredBillingSnapshot)
				assert.Equal(t, "model_price_error", taskErr.Code)
			}
		})
	}
}

func TestSharedTaskBillingExpressionSelectionAndFrozenSettlement(t *testing.T) {
	const baseExpr = `tier("base", u("seconds") * 2)`
	const alphaExpr = `tier("alpha", u("seconds") * 3)`
	const betaExpr = `tier("beta", u("credits") * 5)`
	const aliasExpr = `tier("alias", u("credits") * 7)`
	for _, tc := range []struct {
		name, plugin, model, mapping, modelExpr, mode, wantExpr string
		variants                                                map[string]string
		wantPriceError, profiled                                bool
	}{
		{name: "executing plugin override", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-alpha::declared-model": alphaExpr, "billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "override ignores model mode", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "ratio", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "model expression fallback", plugin: "billing-alpha", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", wantExpr: baseExpr},
		{name: "alias override precedes mapped override", plugin: "billing-beta", model: "alias-model", mapping: `{"alias-model":"declared-model"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr, "billing-beta::alias-model": aliasExpr}, wantExpr: aliasExpr},
		{name: "mapped override precedes model fallback", plugin: "billing-beta", model: "alias-model", mapping: `{"alias-model":"declared-model"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr},
		{name: "unconfigured plugin cannot use another schema", plugin: "billing-beta", model: "declared-model", modelExpr: baseExpr, mode: "tiered_expr", wantPriceError: true},
		{name: "missing usage in skipped branch remains incompatible", plugin: "billing-beta", model: "declared-model", modelExpr: `true ? tier("free", 0) : tier("missing", u("seconds"))`, mode: "tiered_expr", wantPriceError: true},
		{name: "fixed pricing is still rejected", plugin: "billing-beta", model: "declared-model", variants: map[string]string{"billing-beta::declared-model": `tier("fixed", fixed(1))`}, wantPriceError: true},
		{name: "endpoint mapping keeps the declared profile", plugin: "billing-beta", model: "declared-model", mapping: `{"declared-model":"ep-endpoint"}`, modelExpr: baseExpr, mode: "tiered_expr", variants: map[string]string{"billing-beta::declared-model": betaExpr}, wantExpr: betaExpr, profiled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			registry := pluginruntime.NewRegistry()
			for _, spec := range []struct{ key, field, unit string }{{"billing-alpha", "seconds", "second"}, {"billing-beta", "credits", "credit"}} {
				source := strings.ReplaceAll(billingFallbackPlugin, "bill-fallback", spec.key)
				schema := `usageSchema:{` + spec.field + `:{type:"number",unit:"` + spec.unit + `"}}`
				if tc.profiled && spec.key == "billing-beta" {
					// The endpoint ID is undeclared, so only the declared model's profile carries this schema.
					schema = `usageSchema:{seconds:{type:"number",unit:"second"}},usageProfiles:[{models:["declared-model"],schema:{` + spec.field + `:{type:"number",unit:"` + spec.unit + `"}}}]`
				}
				source = strings.Replace(source, `fetchMode:"per_task"`, `fetchMode:"per_task",`+schema, 1)
				source += `export function extractUsage(){return {` + spec.field + `:2};}`
				_, err := registry.Register(source, pluginruntime.Options{})
				require.NoError(t, err)
			}
			variants := tc.variants
			if variants == nil {
				variants = map[string]string{}
			}
			rawVariants, err := common.Marshal(variants)
			require.NoError(t, err)
			modes, err := common.Marshal(map[string]string{"declared-model": tc.mode})
			require.NoError(t, err)
			expressions, err := common.Marshal(map[string]string{"declared-model": tc.modelExpr})
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: string(rawVariants), "billing_setting.billing_mode": string(modes), "billing_setting.billing_expr": string(expressions),
			}))
			c, info := newTaskSubmitContext(t, tc.model, tc.mapping)
			c.Set("group", "default")
			c.Set("task_plugin_key", tc.plugin)
			info.UserGroup = "default"
			info.UsingGroup = "default"
			info.OriginModelName = tc.model
			plugin, ok := registry.Generation().Get(tc.plugin)
			require.True(t, ok)
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
			_, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr) // This fixture stops at reservation, before upstream submission.
			if tc.wantPriceError {
				assert.Equal(t, "model_price_error", taskErr.Code)
				assert.Nil(t, info.TieredBillingSnapshot)
				return
			}
			require.NotNil(t, info.TieredBillingSnapshot, "submission error: %+v", taskErr)
			assert.Equal(t, tc.wantExpr, info.TieredBillingSnapshot.ExprString)
			assert.NotEqual(t, "model_price_error", taskErr.Code)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{billing_setting.PluginBillingExprOption: `{}`, "billing_setting.billing_expr": `{}`}))
			field := "seconds"
			if tc.plugin == "billing-beta" {
				field = "credits"
			}
			result, usage, err := service.EvaluateTaskCompletionUsage(info.TieredBillingSnapshot, map[string]any{field: float64(4)})
			require.NoError(t, err)
			assert.Equal(t, float64(4), usage[field])
			assert.Equal(t, float64(2), info.TieredBillingSnapshot.UsageFacts[field])
			assert.Equal(t, 2*info.TieredBillingSnapshot.EstimatedQuotaAfterGroup, result.ActualQuotaAfterGroup)
			assert.Equal(t, tc.wantExpr, info.TieredBillingSnapshot.ExprString)
		})
	}
}

// Issue #7478: task APIs answer 201 Created or 202 Accepted on submission.
// Every 2xx must reach parseSubmitResponse; only other statuses are upstream
// failures that keep the upstream status and expose only the error message.
func TestRelayTaskSubmitAcceptsAnySuccessfulUpstreamStatus(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"status-echo",name:"Status Echo",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task"};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: response.body.id, taskData: {status: response.statusCode}}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	for _, tc := range []struct {
		status      int
		wantCode    string
		wantMessage string
	}{
		{status: http.StatusOK},
		{status: http.StatusCreated},
		{status: http.StatusAccepted},
		{status: http.StatusBadRequest, wantCode: "fail_to_fetch_task", wantMessage: "upstream body"},
		{status: http.StatusBadGateway, wantCode: "fail_to_fetch_task", wantMessage: taskUpstreamBusyMessage},
	} {
		t.Run(strconv.Itoa(tc.status), func(t *testing.T) {
			saveBillingConfig(t)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
				"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"id":"job-42","message":"upstream body","provider_trace":"vendor-internal"}`))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup = "default", "default"
			info.OriginModelName = "declared-model"
			// An existing reservation stands in for the wallet so the fixture reaches the upstream call.
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, source)

			result, taskErr := RelayTaskSubmit(c, info)
			if tc.wantCode != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, tc.status, taskErr.StatusCode)
				// Both the client response and the user error log (taskErr.Error) omit the envelope.
				assert.Equal(t, tc.wantMessage, taskErr.Message)
				assert.Equal(t, tc.wantMessage, taskErr.Error.Error())
				assert.Nil(t, result)
				return
			}
			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			require.NotNil(t, result)
			assert.Equal(t, "job-42", result.UpstreamTaskID)
			assert.JSONEq(t, `{"status":`+strconv.Itoa(tc.status)+`}`, string(result.TaskData))
		})
	}
}

func TestUpstreamTaskSubmitErrorOmitsProviderEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
	}{
		{"openai style", `{"error":{"type":"invalid_request_error","message":"This variant supports 4-15 seconds","code":"unsupported_duration","submission_created":false}}`, "This variant supports 4-15 seconds"},
		{"string error", `{"error":" quota exceeded "}`, "quota exceeded"},
		{"message field", `{"code":1001,"message":"prompt rejected","request_id":"req-1"}`, "prompt rejected"},
		{"msg field", `{"code":500,"msg":"busy"}`, "busy"},
		{"detail field", `{"detail":"not found"}`, "not found"},
		{"google interactions array", `[{"error":{"code":400,"message":"Unsupported duration for this model.","status":"INVALID_ARGUMENT"}}]`, "Unsupported duration for this model."},
		{"empty nested message falls through", `{"error":{"message":" "},"message":"fallback"}`, "fallback"},
		{"no message", `{"error":{"code":"x"},"trace":"vendor"}`, "上游任务提交失败（状态码 400），请稍后重试。"},
		{"not json", `<html>vendor gateway</html>`, "上游任务提交失败（状态码 400），请稍后重试。"},
		// A New API gateway passes the provider's error body on as its message.
		{"gateway wraps provider body", `{"code":"fail_to_fetch_task","message":"{\"error\":{\"code\":\"InvalidParameter\",\"message\":\"The parameter duration is invalid.\",\"type\":\"BadRequest\"}}","data":null}`, "The parameter duration is invalid."},
		{"ark request id", `{"error":{"code":"InvalidParameter","message":"The parameter ` + "`content[0].video_url.url`" + ` specified in the request is not valid: resource not found. Request id: 02179575018710176557c22fc912c20"}}`, "The parameter `content[0].video_url.url` specified in the request is not valid: resource not found"},
		{"gateway message that only looks like json", `{"code":"fail_to_fetch_task","message":"{\"trace\":\"vendor\"}"}`, `{"trace":"vendor"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskErr := upstreamTaskSubmitError([]byte(tc.body), http.StatusBadRequest, false)
			assert.Equal(t, tc.want, taskErr.Message)
			assert.Equal(t, tc.want, taskErr.Error.Error())
			assert.Equal(t, "fail_to_fetch_task", taskErr.Code)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.False(t, taskErr.UpstreamQuotaExhausted)
		})
	}
}

func TestUpstreamTaskSubmitErrorTranslatesArkInputModeration(t *testing.T) {
	realPerson := `{"error":{"code":"InputImageSensitiveContentDetected.PrivacyInformation","message":"The request failed because the input image 'content[1]' may contain real person. Request id: 021793469344","param":"","type":"BadRequest"}}`
	const realPersonText = "参考图片可能包含真人或可识别人物，未通过上游内容审核，任务未提交，不扣费。请更换参考图片后重试。"
	for _, tc := range []struct {
		name        string
		body        string
		localUpload bool
		want        string
	}{
		{"real person from a URL", realPerson, false, realPersonText},
		{"real person from an uploaded file", realPerson, true, realPersonText + "本地上传的真人照片无法使用，如需使用真人照片，请改用公网图片网址提交。"},
		{
			"real person behind a New API gateway",
			`{"code":"fail_to_fetch_task","message":` + strconv.Quote(realPerson) + `,"data":null}`,
			true, realPersonText + "本地上传的真人照片无法使用，如需使用真人照片，请改用公网图片网址提交。",
		},
		{
			"copyright in several videos",
			`{"error":{"message":"The request failed because the input video 'content[2]' 'content[3]' may be related to copyright restrictions."}}`,
			true, "参考视频可能涉及版权限制，未通过上游内容审核，任务未提交，不扣费。请更换参考视频后重试。",
		},
		{
			"sensitive prompt",
			`{"error":{"message":"The request failed because the input text may contain sensitive information."}}`,
			false, "提示词可能包含敏感内容，未通过上游内容审核，任务未提交，不扣费。请修改提示词后重试。",
		},
		{"other refusal stays as sent", `{"error":{"message":"The parameter ratio is invalid."}}`, true, "The parameter ratio is invalid."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskErr := upstreamTaskSubmitError([]byte(tc.body), http.StatusBadRequest, tc.localUpload)
			assert.Equal(t, tc.want, taskErr.Message)
			assert.Equal(t, "fail_to_fetch_task", taskErr.Code)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.False(t, taskErr.UpstreamQuotaExhausted)
		})
	}
}

func TestUpstreamTaskSubmitErrorHidesOverloadAndGatewayDetails(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"key scoped rate limit", http.StatusTooManyRequests, `{"error":{"message":"Request rate limit exceeded for this API key sk-vendor","type":"rate_limit_error"}}`},
		{"gateway html", http.StatusBadGateway, "<html>\n<head><title>502 Bad Gateway</title></head>\n<body><center>nginx</center></body>\n</html>\n"},
		{"internal error message", http.StatusInternalServerError, `{"error":{"message":"dial tcp 10.0.0.8:443: connect: connection refused"}}`},
		{"unavailable", http.StatusServiceUnavailable, `{"message":"vendor pool vp-3 drained"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskErr := upstreamTaskSubmitError([]byte(tc.body), tc.status, false)
			assert.Equal(t, taskUpstreamBusyMessage, taskErr.Message)
			assert.Equal(t, taskUpstreamBusyMessage, taskErr.Error.Error())
			assert.Equal(t, tc.status, taskErr.StatusCode, "the status still drives the retry rules")
			assert.False(t, taskErr.UpstreamQuotaExhausted)
		})
	}
}

// The provider account behind a channel ran out of balance: the customer is
// told about a temporary outage, never about a balance.
func TestUpstreamTaskSubmitErrorReportsExhaustedProviderAccount(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"new-api pre-consume", http.StatusForbidden, `{"error":{"message":"预扣费额度失败, 用户剩余额度: ＄0.012, 需要预扣费额度: ＄0.500","type":"new_api_error"}}`},
		{"quota code without message", http.StatusForbidden, `{"error":{"type":"insufficient_user_quota"}}`},
		{"user quota message", http.StatusForbidden, `{"error":{"message":"用户额度不足，剩余额度: ＄0.000000"}}`},
		{"translated new-api pre-consume", http.StatusForbidden, `{"error":{"message":"Not enough quota to pre-consume for this request: ＄0.012 remaining, ＄0.500 required"}}`},
		{"translated new-api user quota", http.StatusForbidden, `{"message":"Insufficient user quota, remaining quota: ＄0.000000"}`},
		{"zh-TW new-api user quota", http.StatusForbidden, `{"error":{"message":"使用者額度不足，剩餘額度：＄0.000000"}}`},
		{"88API balance below the reserve", http.StatusForbidden, `{"error":{"message":"余额不足：当前余额 ¥5.00，本次需要预留 ¥12.84（按请求参数预估，完成后按实际用量多退少补）。请充值后重试。"}}`},
		{"88API zh-TW balance", http.StatusForbidden, `{"error":{"message":"餘額不足：目前餘額 ¥0.00，請儲值後重試。"}}`},
		{"88API English balance", http.StatusForbidden, `{"error":{"message":"Insufficient balance: your balance is ¥0.00. Please top up and try again."}}`},
		{"88API English token quota", http.StatusForbidden, `{"error":{"message":"Insufficient token quota: this token has ¥2.00 left, and this request needs ¥12.84 reserved."}}`},
		{"payment required", http.StatusPaymentRequired, `{"code":402,"msg":"积分不足"}`},
		{"payment required without body", http.StatusPaymentRequired, ``},
		// A Google Cloud project reached the spend cap set on its budget; the text names the project.
		{"vertex spend cap", http.StatusForbidden, `{"error":{"code":403,"message":"Spend cap breached for project: projects/774708994693 for service: aiplatform.googleapis.com. Correlation id: -540391929641841322","status":"PERMISSION_DENIED"}}`},
		{"openai quota", http.StatusTooManyRequests, `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`},
		{"credit balance", http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the API."}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskErr := upstreamTaskSubmitError([]byte(tc.body), tc.status, false)
			assert.True(t, taskErr.UpstreamQuotaExhausted)
			assert.Equal(t, "upstream_unavailable", taskErr.Code)
			assert.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
			assert.Equal(t, taskUpstreamUnavailableMessage, taskErr.Message)
			assert.Equal(t, taskUpstreamUnavailableMessage, taskErr.Error.Error())
			assert.False(t, taskErr.LocalError, "the channel is still processed as an upstream failure")
			assert.False(t, taskErr.UpstreamBillingDisabled, "a balance recovers with a top-up")
		})
	}
	// Customer-side limits reported by the provider are not account exhaustion.
	for _, body := range []string{`{"error":{"message":"The video duration exceeds the limit"}}`, `{"error":{"message":"prompt quota exceeded for this request"}}`} {
		assert.False(t, upstreamTaskSubmitError([]byte(body), http.StatusBadRequest, false).UpstreamQuotaExhausted, body)
	}
}

// A Google Cloud project whose billing stopped reads as the same temporary
// outage and fails over, and is also marked so its channel gets disabled.
// Bodies follow Vertex Veo (object) and Gemini Omni Interactions (array)
// responses logged on 2026-10-21.
func TestUpstreamTaskSubmitErrorMarksStoppedGoogleBilling(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"veo object", `{"error":{"code":403,"message":"This API method requires billing to be enabled. Please enable billing on project #project-e982ec36 by visiting https://console.developers.google.com/billing/enable?project=project-e982ec36 then retry.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"BILLING_DISABLED","domain":"googleapis.com","metadata":{"consumer":"projects/project-e982ec36","service":"aiplatform.googleapis.com"}}]}}`},
		{"interactions array", `[{"error":{"code":403,"message":"This API method requires billing to be enabled. Please enable billing on project #project-e982ec36 then retry.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"BILLING_DISABLED","domain":"googleapis.com"}]}}]`},
		{"reason without the sentence", `{"error":{"code":403,"message":"Permission denied.","status":"PERMISSION_DENIED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"BILLING_DISABLED"}]}}`},
		{"sentence without details", `{"error":{"code":403,"message":"This API method requires billing to be enabled.","status":"PERMISSION_DENIED"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskErr := upstreamTaskSubmitError([]byte(tc.body), http.StatusForbidden, false)
			assert.True(t, taskErr.UpstreamQuotaExhausted)
			assert.True(t, taskErr.UpstreamBillingDisabled)
			assert.Equal(t, http.StatusServiceUnavailable, taskErr.StatusCode)
			assert.Equal(t, taskUpstreamUnavailableMessage, taskErr.Message)
			assert.NotContains(t, taskErr.Error.Error(), "project")
		})
	}
	other := upstreamTaskSubmitError([]byte(`{"error":{"code":403,"message":"Permission denied on resource.","status":"PERMISSION_DENIED","details":[{"reason":"IAM_PERMISSION_DENIED"}]}}`), http.StatusForbidden, false)
	assert.False(t, other.UpstreamBillingDisabled)
	assert.False(t, other.UpstreamQuotaExhausted)
}

func TestModelPriceAndTransportErrorsKeepDetailsOutOfCustomerText(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	priceErr := modelPriceTaskError(c, errors.New("task model SD2.0 4K has no usage expression or meter"))
	assert.Equal(t, "model_price_error", priceErr.Code)
	assert.Equal(t, http.StatusBadRequest, priceErr.StatusCode)
	assert.Equal(t, taskModelPriceErrorMessage, priceErr.Message)
	assert.Equal(t, taskModelPriceErrorMessage, priceErr.Error.Error(), "the customer's error log gets the same text")

	transportErr := taskRequestFailedError(c, 113, errors.New(`setup request header failed: get access token: Post "https://oauth2.vendor.example/token": socks connect tcp 10.1.2.3:1080->oauth2.vendor.example:443: unknown error`))
	assert.Equal(t, "do_request_failed", transportErr.Code)
	assert.Equal(t, http.StatusInternalServerError, transportErr.StatusCode)
	assert.Equal(t, taskUpstreamConnectMessage, transportErr.Message)
	assert.Equal(t, taskUpstreamConnectMessage, transportErr.Error.Error())

	hookErr := taskRequestFailedError(c, 113, &pluginruntime.HookError{Message: "素材格式不正确，请提供素材链接或有效的上传文件。"})
	assert.Equal(t, "素材格式不正确，请提供素材链接或有效的上传文件。", hookErr.Message, "plugin messages are already written for customers")
}

// A retry prices the plugin it lands on from scratch and holds that price
// before the upstream sees the request. Plugin A fails upstream on the first
// attempt; the retry runs on plugin B, pinned the way
// SetupContextForSelectedChannel pins another candidate plugin's channel.
func TestRelayTaskSubmitRetryRepricesAndReservesBeforeUpstream(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"KEY",name:"KEY",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",usageSchema:{seconds:{type:"number",unit:"second",description:"Video generation unit price"}}};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) { return {taskId: response.body.id}; }
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
export function extractUsage() { return {seconds:2}; }
`
	pricier := map[string]string{"retry-a::declared-model": `tier("a", u("seconds") * 0.05)`, "retry-b::declared-model": `tier("b", u("seconds") * 0.4)`}
	for _, tc := range []struct {
		name, perCallPrice, wantCode string
		expressions                  map[string]string
		wallet, wantQuota            int
		wantSubmitted                []string
	}{
		{name: "per-call plugin drops the previous expression", expressions: map[string]string{"retry-a::declared-model": `tier("a", u("seconds") * 0.02)`}, perCallPrice: `{"declared-model":0.04}`, wallet: 1 << 30, wantQuota: 40000, wantSubmitted: []string{"a", "b"}},
		{name: "pricier plugin is held before submission", expressions: pricier, perCallPrice: `{}`, wallet: 1 << 30, wantQuota: 400000, wantSubmitted: []string{"a", "b"}},
		{name: "unaffordable plugin is never submitted", expressions: pricier, perCallPrice: `{}`, wallet: 100000, wantCode: "insufficient_user_quota", wantSubmitted: []string{"a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			savedPrices := ratio_setting.ModelPrice2JSONString()
			t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices)) })
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(tc.perCallPrice))
			expressions, err := common.Marshal(tc.expressions)
			require.NoError(t, err)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				billing_setting.PluginBillingExprOption: string(expressions),
				"billing_setting.billing_mode":          `{}`,
				"billing_setting.billing_expr":          `{}`,
				"group_ratio_setting.group_ratio":       `{"default":1}`,
			}))
			registry := pluginruntime.NewRegistry()
			for _, key := range []string{"retry-a", "retry-b"} {
				_, err := registry.Register(strings.ReplaceAll(source, "KEY", key), pluginruntime.Options{})
				require.NoError(t, err)
			}
			// The fake stands in for the session the first attempt created; its
			// limit is the most the wallet can hold.
			billing := &imageReservation{limit: tc.wallet}
			var submitted []string
			var heldAtSubmit []int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempt, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
				submitted = append(submitted, attempt)
				heldAtSubmit = append(heldAtSubmit, billing.held)
				w.Header().Set("Content-Type", "application/json")
				if attempt == "a" {
					w.WriteHeader(http.StatusInternalServerError)
				}
				_, _ = w.Write([]byte(`{"id":"job-` + attempt + `"}`))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup, info.OriginModelName = "default", "default", "declared-model"
			info.Billing = billing
			var result *TaskSubmitResult
			var taskErr *dto.TaskError
			for _, attempt := range []string{"a", "b"} {
				plugin, ok := registry.Generation().Get("retry-" + attempt)
				require.True(t, ok)
				c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Generation: registry.Generation(), Plugin: plugin})
				c.Set("task_plugin_key", plugin.Meta.Key)
				common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL+"/"+attempt)
				result, taskErr = RelayTaskSubmit(c, info)
				if attempt == "a" {
					require.NotNil(t, taskErr)
					require.Equal(t, http.StatusInternalServerError, taskErr.StatusCode, "the first attempt fails upstream and is retried")
				}
			}

			require.Equal(t, tc.wantSubmitted, submitted)
			if tc.wantCode != "" {
				require.NotNil(t, taskErr)
				assert.Equal(t, tc.wantCode, taskErr.Code)
				assert.Equal(t, http.StatusForbidden, taskErr.StatusCode)
				return
			}
			require.Nil(t, taskErr, "submission error: %+v", taskErr)
			assert.Equal(t, tc.wantQuota, result.Quota)
			assert.Equal(t, tc.wantQuota, heldAtSubmit[1], "plugin B must not see the request before its price is held")
			if tc.perCallPrice != `{}` {
				assert.Nil(t, info.TieredBillingSnapshot, "a per-call plugin must not settle with the previous plugin's expression")
				return
			}
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, tc.expressions["retry-b::declared-model"], info.TieredBillingSnapshot.ExprString)
		})
	}
}

// A plugin that declares submit-errors@1 words rejected submissions itself:
// parseSubmitResponse receives the non-2xx response and the message it throws
// reaches the customer. The upstream status still drives the retry rules, an
// exhausted provider account stays the host's, and a hook that returns leaves
// the host's wording.
func TestRelayTaskSubmitLetsPluginWordRejectedSubmission(t *testing.T) {
	service.InitHttpClient()
	const source = `
export const meta = {apiVersion:1,key:"status-words",name:"Status Words",version:"1.0.0",author:{name:"Test"},models:["declared-model"],fetchMode:"per_task",requiredCapabilities:["submit-errors@1"]};
export function buildSubmitRequest(ctx) { return {url: ctx.baseUrl+"/submit", method:"POST", body:{model: ctx.model}, action:"text_to_video"}; }
export function parseSubmitResponse(ctx, response) {
  if (response.statusCode >= 400 && response.body && response.body.code === "invalid_request") throw new Error("素材无法下载，请换成公开的 https 链接，本次不扣费。");
  if (response.statusCode >= 500) throw new Error("视频服务暂时繁忙，请稍后重试，本次不扣费。");
  if (response.statusCode >= 400) return {taskId: "ignored"};
  return {taskId: response.body.id};
}
export function buildQueryRequest(ctx) { return {url: ctx.baseUrl+"/query"}; }
export function parseTaskResult() { return {status:"SUCCESS"}; }
`
	for _, tc := range []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
		wantQuota   bool
		wantWorded  bool
	}{
		{"plugin words a 400", http.StatusBadRequest, `{"code":"invalid_request","message":"请求格式无效，请检查 JSON 请求体。","request_id":"req-9"}`, "fail_to_fetch_task", "素材无法下载，请换成公开的 https 链接，本次不扣费。", false, true},
		{"plugin words a 502", http.StatusBadGateway, `<html>bad gateway</html>`, "fail_to_fetch_task", "视频服务暂时繁忙，请稍后重试，本次不扣费。", false, true},
		{"hook that returns keeps the host message", http.StatusUnprocessableEntity, `{"message":"duration out of range"}`, "fail_to_fetch_task", "duration out of range", false, false},
		{"exhausted provider account stays the host's", http.StatusPaymentRequired, `{"code":"invalid_request","msg":"积分不足"}`, "upstream_unavailable", taskUpstreamUnavailableMessage, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saveBillingConfig(t)
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"billing_setting.billing_mode": `{"declared-model":"tiered_expr"}`,
				"billing_setting.billing_expr": `{"declared-model":"tier(\"flat\", 3)"}`,
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			c, info := newTaskSubmitContext(t, "declared-model", "")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			c.Set("group", "default")
			info.UserGroup, info.UsingGroup = "default", "default"
			info.OriginModelName = "declared-model"
			info.Billing = &imageReservation{limit: 1 << 30}
			pinMappingOrderPlugin(t, c, source)

			result, taskErr := RelayTaskSubmit(c, info)
			require.NotNil(t, taskErr)
			assert.Nil(t, result)
			assert.Equal(t, tc.wantCode, taskErr.Code)
			assert.Equal(t, tc.wantMessage, taskErr.Message)
			assert.Equal(t, tc.wantMessage, taskErr.Error.Error(), "the user error log carries the same wording")
			assert.Equal(t, tc.wantQuota, taskErr.UpstreamQuotaExhausted)
			assert.Equal(t, tc.wantWorded, taskErr.PluginWorded, "only the plugin's own wording may pass native routes on a 5xx")
			assert.False(t, taskErr.LocalError, "an upstream rejection keeps the channel retry rules")
			if !tc.wantQuota {
				assert.Equal(t, tc.status, taskErr.StatusCode)
			}
		})
	}
}
