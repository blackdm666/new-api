package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	relaykitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type TaskSubmitResult struct {
	UpstreamTaskID string
	TaskData       []byte
	ClientResponse any
	Platform       constant.TaskPlatform
	Quota          int
	Immediate      *relaycommon.TaskInfo
	PluginState    []byte
	//PerCallPrice   types.PriceData
}

const originTaskBillingRatiosContextKey = "origin_task_billing_ratios"

// ResolveOriginTask 处理基于已有任务的提交（remix / continuation）：
// 查找原始任务、从中提取模型名称、将渠道锁定到原始任务的渠道
// （通过 info.LockedChannel，重试时复用同一渠道并轮换 key），
// 以及提取 OtherRatios（时长、分辨率）。
// 该函数在控制器的重试循环之前调用一次，其结果通过 info 字段和上下文持久化。
func ResolveOriginTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	// 检测 remix action
	path := c.Request.URL.Path
	if strings.Contains(path, "/v1/videos/") && strings.HasSuffix(path, "/remix") {
		info.Action = constant.TaskActionRemix
	}

	// 提取 remix 任务的 video_id
	if info.Action == constant.TaskActionRemix {
		videoID := c.Param("video_id")
		if strings.TrimSpace(videoID) == "" {
			return service.TaskErrorWrapperLocal(fmt.Errorf("video_id is required"), "invalid_request", http.StatusBadRequest)
		}
		info.OriginTaskID = videoID
	}

	if info.OriginTaskID == "" {
		return nil
	}

	// 查找原始任务
	originTask, exist, err := model.GetByTaskId(info.UserId, info.OriginTaskID)
	if err != nil {
		return service.TaskErrorWrapper(err, "get_origin_task_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}
	if !exist {
		return service.TaskErrorWrapperLocal(errors.New("task_origin_not_exist"), "task_not_exist", http.StatusBadRequest)
	}

	// 从原始任务推导模型名称
	if info.OriginModelName == "" {
		if originTask.Properties.OriginModelName != "" {
			info.OriginModelName = originTask.Properties.OriginModelName
		} else if originTask.Properties.UpstreamModelName != "" {
			info.OriginModelName = originTask.Properties.UpstreamModelName
		} else {
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			if m, ok := taskData["model"].(string); ok && m != "" {
				info.OriginModelName = m
			}
		}
	}

	// 锁定到原始任务的渠道（重试时复用同一渠道，轮换 key）
	ch, err := model.GetChannelById(originTask.ChannelId, true)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "channel_not_found", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "task_channel_disable", http.StatusBadRequest)
	}
	info.LockedChannel = ch

	if originTask.ChannelId != info.ChannelId {
		key, _, newAPIError := ch.GetNextEnabledKey()
		if newAPIError != nil {
			return service.TaskErrorWrapper(newAPIError, "channel_no_available_key", newAPIError.StatusCode, common.UpstreamAddresses(c)...)
		}
		common.SetContextKey(c, constant.ContextKeyChannelKey, key)
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, ch.GetBaseURL())
		common.SetContextKey(c, constant.ContextKeyChannelId, originTask.ChannelId)

		info.ChannelBaseUrl = ch.GetBaseURL()
		info.ChannelId = originTask.ChannelId
		info.ChannelType = ch.Type
		info.ApiKey = key
	}

	// 提取 remix 参数（时长、分辨率 → OtherRatios）
	if info.Action == constant.TaskActionRemix {
		if originTask.PrivateData.BillingContext != nil {
			// 新的 remix 逻辑：直接从原始任务的 BillingContext 中提取 OtherRatios（如果存在）
			for s, f := range originTask.PrivateData.BillingContext.OtherRatios {
				info.PriceData.AddOtherRatio(s, f)
			}
		} else {
			// 旧的 remix 逻辑：直接从 task data 解析 seconds 和 size（如果存在）
			var taskData map[string]any
			_ = common.Unmarshal(originTask.Data, &taskData)
			secondsStr, _ := taskData["seconds"].(string)
			seconds, _ := strconv.Atoi(secondsStr)
			if seconds <= 0 {
				seconds = 4
			}
			// 历史任务数据可能包含未经校验的时长，作为计费乘数前必须钳制
			if seconds > relaycommon.MaxTaskDurationSeconds {
				seconds = relaycommon.MaxTaskDurationSeconds
			}
			sizeStr, _ := taskData["size"].(string)
			info.PriceData.AddOtherRatio("seconds", float64(seconds))
			info.PriceData.AddOtherRatio("size", 1)
			if sizeStr == "1792x1024" || sizeStr == "1024x1792" {
				info.PriceData.AddOtherRatio("size", 1.666667)
			}
		}
		c.Set(originTaskBillingRatiosContextKey, info.PriceData.OtherRatios())
	}

	return nil
}

// ApplyChannelPin copies plugin-declared origin-task facts from the prepare
// context onto RelayInfo and, when the resolved pin retries on the same
// channel, writes LockedChannel. ResolveOriginTask is unchanged.
func ApplyChannelPin(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if info == nil {
		return nil
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	if tasks, ok := common.GetContextKeyType[[]*model.Task](c, constant.ContextKeyOriginTasks); ok {
		refs := make([]relaycommon.OriginTaskRef, 0, len(tasks))
		for _, task := range tasks {
			if task == nil {
				continue
			}
			refs = append(refs, relaycommon.OriginTaskRef{
				TaskID:         task.TaskID,
				UpstreamTaskID: task.GetUpstreamTaskID(),
				Action:         task.Action,
				Status:         string(task.Status),
				Data:           append([]byte(nil), task.Data...),
			})
		}
		info.OriginTasks = refs
	}
	pin, found, _ := service.GetChannelConstraints(c).ResolvedPin()
	if !found || pin.RetryMode != dto.PinRetrySameChannel {
		return nil
	}
	ch, err := model.CacheGetChannel(pin.ChannelId)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "origin_task_channel_disabled", http.StatusBadRequest)
	}
	if ch.Status != common.ChannelStatusEnabled {
		return service.TaskErrorWrapperLocal(errors.New("the channel of the origin task is disabled"), "origin_task_channel_disabled", http.StatusBadRequest)
	}
	info.LockedChannel = ch
	return nil
}

// ApplyOriginTaskAffinity is the compatibility name for ApplyChannelPin.
func ApplyOriginTaskAffinity(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	return ApplyChannelPin(c, info)
}

// RelayTaskSubmit 完成 task 提交的全部流程（每次尝试调用一次）：
// 刷新渠道元数据 → 确定 platform/adaptor → 验证请求 →
// 估算计费(EstimateBilling) → 计算价格 → 预扣费（重试时补足差额）→
// 构建/发送/解析上游请求 → 提交后计费调整(AdjustBillingOnSubmit)。
// 共享控制器编排负责未落库退款、最终额度预留、落库和结算。
func RelayTaskSubmit(c *gin.Context, info *relaycommon.RelayInfo) (*TaskSubmitResult, *dto.TaskError) {
	info.InitChannelMeta(c)

	// 1. 确定 platform → 创建适配器
	platform := constant.TaskPlatform(c.GetString("platform"))
	if platform == "" {
		platform = GetTaskPlatform(c)
	}
	platform, adaptor := getTaskAdaptorForRequest(c, platform)
	if adaptor == nil {
		code, message := TaskPlatformUnavailableError(platform)
		return nil, service.TaskErrorWrapperLocal(errors.New(message), code, http.StatusBadRequest)
	}
	// buildSubmitRequest runs during validation and the unreleased plugin
	// contract exposes this host-generated id to that hook.
	if info.PublicTaskID == "" {
		info.PublicTaskID = model.GenerateTaskID()
	}

	modelName := info.OriginModelName
	adaptor.Init(info)
	// Plugin submit hooks run during ValidateRequestAndSetAction and cache the
	// upstream body. OriginModelName is already seeded on that line (protocol
	// resolved_task_model, legacy submit, or GenRelayInfo original_model), so
	// map before validation. The empty-name CoverTaskActionToModelName
	// synthesis happens after validate and cannot move; skip the late block
	// when early mapping ran so a chain is never applied twice.
	mappedBeforeValidate := info.OriginModelName != ""
	if mappedBeforeValidate {
		info.UpstreamModelName = info.OriginModelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}
	if taskErr := adaptor.ValidateRequestAndSetAction(c, info); taskErr != nil {
		return nil, taskErr
	}
	if callbackURL := strings.TrimSpace(info.CallbackURL); callbackURL != "" {
		if len(callbackURL) > 2048 {
			return nil, service.TaskErrorWrapperLocal(errors.New("callback_url must not exceed 2048 characters"), "invalid_callback_url", http.StatusBadRequest)
		}
		if err := service.ValidateSSRFProtectedFetchURL(callbackURL); err != nil {
			return nil, service.TaskErrorWrapperLocal(fmt.Errorf("callback_url rejected: %w", err), "invalid_callback_url", http.StatusBadRequest)
		}
	}

	// 4. 少数不在入站请求中直接携带模型名的旧任务协议，需要在
	// 适配器确定 action 后推导公开模型名，再通过同一全局机制解析映射。
	if modelName == "" {
		modelName = service.CoverTaskActionToModelName(platform, info.Action)
	}

	if !mappedBeforeValidate {
		info.OriginModelName = modelName
		info.UpstreamModelName = modelName
		if err := helper.ModelMappedHelper(c, info, nil); err != nil {
			return nil, service.TaskErrorWrapperLocal(err, "model_mapping_failed", http.StatusBadRequest)
		}
	}

	// 6. 价格计算：基础模型价格
	info.OriginModelName = modelName
	var preservedRatios map[string]float64
	if value, ok := c.Get(originTaskBillingRatiosContextKey); ok {
		preservedRatios, _ = value.(map[string]float64)
	}
	var priceData types.PriceData
	var err error
	pluginKey := c.GetString("task_plugin_key")
	pinnedValue, _ := c.Get(jsplugin.ContextKeyPinnedPlugin)
	pinnedPlugin, _ := pinnedValue.(jsplugin.PinnedPlugin)
	if pinnedPlugin.Plugin != nil {
		pluginKey = pinnedPlugin.Plugin.Meta.Key
	}
	exprStr, exists := billing_setting.ResolveTaskBillingExpr(pluginKey, modelName, info.UpstreamModelName)
	useTiered := exists || billing_setting.GetBillingMode(modelName) == billing_setting.BillingModeTieredExpr
	// A retry may select a provider with a different billing mode.
	info.TieredBillingSnapshot = nil
	if useTiered {
		provider, supported := adaptor.(channel.TaskUsageFactsProvider)
		if billingexpr.UsesFixedPricing(exprStr) {
			return nil, modelPriceTaskError(c, fmt.Errorf("fixed pricing is not supported for task usage expressions"))
		}
		if !exists || !supported {
			return nil, modelPriceTaskError(c, fmt.Errorf("task model %s has no usage expression or meter", modelName))
		}
		sharedModel := len(model.TaskPluginsForModel(pinnedPlugin.Generation, modelName)) > 1 || pinnedPlugin.Generation.SharedModel(info.UpstreamModelName)
		if sharedModel && pinnedPlugin.Plugin != nil {
			schema, _ := pinnedPlugin.Plugin.Meta.UsageForModels(info.UpstreamModelName, modelName)
			if !billing_setting.TaskExprCompatible(exprStr, schema) {
				return nil, modelPriceTaskError(c, fmt.Errorf("task model %s pricing is not configured for plugin %s", modelName, pluginKey))
			}
		}
		var facts map[string]any
		if validatedProvider, ok := adaptor.(channel.TaskValidatedUsageFactsProvider); ok {
			facts, err = validatedProvider.ExtractUsageFactsValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			facts = provider.ExtractUsageFacts(c, info)
		}
		estimatedFacts := service.SplitTaskEstimatedFacts(facts)
		cost, trace, runErr := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: facts})
		if runErr != nil || cost < 0 {
			if runErr == nil {
				runErr = fmt.Errorf("negative task expression result")
			}
			return nil, modelPriceTaskError(c, runErr)
		}
		groupRatioInfo := helper.HandleGroupRatio(c, info)
		quota, clamp := common.QuotaRoundChecked(cost * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		noteTaskQuotaClamp(info, clamp)
		priceData = types.PriceData{Quota: quota, QuotaToPreConsume: quota, GroupRatioInfo: groupRatioInfo}
		info.TieredBillingSnapshot = &billingexpr.BillingSnapshot{BillingMode: billing_setting.BillingModeTieredExpr, ModelName: modelName, ExprString: exprStr, ExprHash: billingexpr.ExprHashString(exprStr), GroupRatio: groupRatioInfo.GroupRatio, EstimatedQuotaBeforeGroup: cost * common.QuotaPerUnit, EstimatedQuotaAfterGroup: quota, EstimatedTier: trace.MatchedTier, QuotaPerUnit: common.QuotaPerUnit, ExprVersion: billingexpr.ExprVersion(exprStr), TaskUsageBilling: true, UsageFacts: facts, EstimatedFacts: estimatedFacts}
	} else {
		priceData, err = helper.ModelPriceHelperPerCall(c, info)
		if err != nil {
			return nil, modelPriceTaskError(c, err)
		}
	}
	info.PriceData = priceData
	mergeTaskBillingRatios(&info.PriceData, preservedRatios)

	// 7. 计费估算：让适配器根据用户请求提供 OtherRatios（时长、分辨率等）
	//    必须在 ModelPriceHelperPerCall 之后调用（它会重建 PriceData）。
	//    ResolveOriginTask 可能已在 remix 路径中预设了 OtherRatios，此处合并。
	if info.TieredBillingSnapshot == nil {
		var estimatedRatios map[string]float64
		if validatedProvider, ok := adaptor.(channel.TaskValidatedBillingProvider); ok {
			estimatedRatios, err = validatedProvider.EstimateBillingValidated(c, info)
			if err != nil {
				return nil, service.TaskErrorWrapperLocal(err, "plugin_usage_invalid", http.StatusBadRequest)
			}
		} else {
			estimatedRatios = adaptor.EstimateBilling(c, info)
		}
		if len(estimatedRatios) > 0 {
			for k, v := range estimatedRatios {
				info.PriceData.AddOtherRatio(k, v)
			}
		}
	}
	if err := ensureTaskBillingRatios(c, modelName, &info.PriceData); err != nil {
		return nil, service.TaskErrorWrapperLocal(err, "invalid_billing_ratios", http.StatusBadRequest)
	}

	// 6. 将 OtherRatios 应用到基础额度（饱和转换，防止溢出成负数）
	if info.TieredBillingSnapshot == nil && !billing_setting.IsTaskPerRequestBilling(modelName) {
		quotaWithRatios := info.PriceData.ApplyOtherRatiosToFloat(float64(info.PriceData.Quota))
		quota, clamp := common.QuotaFromFloatChecked(quotaWithRatios)
		info.PriceData.Quota = quota
		noteTaskQuotaClamp(info, clamp)
	}

	// 7. 预扣费：首次尝试创建计费会话；重试时会话已存在，换到更贵的渠道要在
	//    发起上游请求前补足预扣，余额不足就不发请求。
	if info.Billing != nil || !info.PriceData.FreeModel {
		info.ForcePreConsume = true
		if apiErr := service.PreConsumeBilling(c, info.PriceData.Quota, info); apiErr != nil {
			return nil, service.TaskErrorFromAPIError(apiErr)
		}
	}

	// 10. 构建请求体
	requestBody, err := adaptor.BuildRequestBody(c, info)
	if err != nil {
		return nil, service.TaskErrorWrapper(err, "build_request_failed", http.StatusInternalServerError, common.UpstreamAddresses(c)...)
	}

	// 11. 发送请求
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return nil, taskRequestFailedError(c, info.ChannelId, err)
	}
	if resp == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("upstream returned an empty response"), "fail_to_fetch_task", http.StatusBadGateway)
	}
	defer resp.Body.Close()
	// Any 2xx is a successful submission: task APIs commonly answer 201 Created
	// or 202 Accepted, and parseSubmitResponse receives the exact status code.
	if resp.StatusCode/100 != 2 {
		responseBody, _ := io.ReadAll(resp.Body)
		// The raw body reaches both the client and the user's error log, and its
		// envelope, codes and URLs can identify the upstream. Only its error
		// message is public; the body stays in the server log for diagnosis.
		logger.LogWarn(c, fmt.Sprintf("task upstream rejected submission (channel #%d, status %d): %s", info.ChannelId, resp.StatusCode, common.LocalLogPreview(string(responseBody))))
		taskErr := upstreamTaskSubmitError(responseBody, resp.StatusCode, strings.HasPrefix(c.ContentType(), "multipart/"))
		// An exhausted provider account stays the host's: it alerts the channel
		// and fails over, whatever the plugin would call it.
		if wording, ok := adaptor.(channel.TaskSubmitErrorWording); ok && !taskErr.UpstreamQuotaExhausted {
			if message, handled := wording.WordSubmitError(c, resp, responseBody, info); handled {
				worded := service.TaskErrorWrapper(errors.New(message), "fail_to_fetch_task", resp.StatusCode)
				worded.PluginWorded = true
				return nil, worded
			}
		}
		return nil, taskErr
	}

	// 10. Parse only. The controller presents the response after the durable
	// task barrier and billing settlement.
	parsed, taskErr := adaptor.ParseResponse(c, resp, info)
	if taskErr != nil {
		return nil, taskErr
	}
	if parsed == nil {
		return nil, service.TaskErrorWrapperLocal(errors.New("task adaptor returned an empty response"), "plugin_submit_response_invalid", http.StatusBadGateway)
	}

	// 14. 提交后计费调整：让适配器根据上游实际返回调整 OtherRatios
	finalQuota := info.PriceData.Quota
	if info.TieredBillingSnapshot == nil && !billing_setting.IsTaskPerRequestBilling(modelName) {
		if adjustedRatios := adaptor.AdjustBillingOnSubmit(info, parsed.TaskData); len(adjustedRatios) > 0 {
			if adjustedQuota, ok := recalcQuotaFromRatios(info, adjustedRatios); ok {
				finalQuota = adjustedQuota
				info.PriceData.ReplaceOtherRatios(adjustedRatios)
				info.PriceData.Quota = finalQuota
			}
		}
	}
	if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusFailure {
		finalQuota = 0
	} else if snap := info.TieredBillingSnapshot; snap != nil {
		if parsed.Immediate != nil && parsed.Immediate.Status == model.TaskStatusSuccess && len(parsed.Immediate.UsageFacts) > 0 {
			settlement, facts, err := service.EvaluateTaskCompletionUsage(snap, parsed.Immediate.UsageFacts)
			if err != nil {
				logger.LogWarn(c, common.LogText("task immediate usage settlement failed; retaining reserved quota: %v", err))
			} else {
				finalQuota = settlement.ActualQuotaAfterGroup
				snap.UsageFacts = facts
				snap.EstimatedTier = settlement.MatchedTier
				snap.ToolSurcharges = settlement.ToolSurcharges
				snap.EstimatedFacts = service.RemainingTaskEstimates(snap.EstimatedFacts, parsed.Immediate.UsageFacts)
				noteTaskQuotaClamp(info, settlement.Clamp)
			}
		}
	}

	info.PriceData.Quota = finalQuota

	return &TaskSubmitResult{
		UpstreamTaskID: parsed.UpstreamTaskID,
		TaskData:       parsed.TaskData,
		ClientResponse: parsed.ClientResponse,
		Platform:       platform,
		Quota:          finalQuota,
		Immediate:      parsed.Immediate,
		PluginState:    parsed.PluginState,
	}, nil
}

func mergeTaskBillingRatios(priceData *types.PriceData, ratios map[string]float64) {
	for name, ratio := range ratios {
		priceData.AddOtherRatio(name, ratio)
	}
}

func ensureTaskBillingRatios(c *gin.Context, modelName string, priceData *types.PriceData) error {
	mode := billing_setting.GetBillingMode(modelName)
	if mode != billing_setting.BillingModePerSecond || priceData.HasOtherRatio("seconds") {
		return validateTaskBillingRatios(modelName, *priceData)
	}
	if req, err := relaycommon.GetTaskRequest(c); err == nil {
		seconds := req.Duration
		if seconds == 0 && req.Seconds != "" {
			seconds, _ = strconv.Atoi(req.Seconds)
		}
		if seconds > 0 {
			priceData.AddOtherRatio("seconds", float64(seconds))
		}
	}
	return validateTaskBillingRatios(modelName, *priceData)
}

func validateTaskBillingRatios(modelName string, priceData types.PriceData) error {
	mode := billing_setting.GetBillingMode(modelName)
	if mode != billing_setting.BillingModePerRequest && mode != billing_setting.BillingModePerSecond {
		return nil
	}
	if !priceData.UsePrice {
		return fmt.Errorf("fixed billing mode %s requires ModelPrice for model %s", mode, modelName)
	}
	if mode == billing_setting.BillingModePerRequest {
		return nil
	}
	seconds, ok := priceData.OtherRatios()["seconds"]
	if !ok {
		return fmt.Errorf("per-second billing requires a seconds ratio for model %s", modelName)
	}
	if seconds > relaycommon.MaxTaskDurationSeconds {
		return fmt.Errorf("per-second billing duration for model %s exceeds %d seconds", modelName, relaycommon.MaxTaskDurationSeconds)
	}
	return nil
}

// recalcQuotaFromRatios 根据 adjustedRatios 重新计算 quota。
// 公式: baseQuota × ∏(ratio) — 其中 baseQuota 是不含 OtherRatios 的基础额度。
func recalcQuotaFromRatios(info *relaycommon.RelayInfo, ratios map[string]float64) (int, bool) {
	// 从 PriceData 获取不含 OtherRatios 的基础价格
	baseQuota := info.PriceData.RemoveOtherRatiosFromFloat(float64(info.PriceData.Quota))
	priceData := info.PriceData
	if !priceData.ReplaceOtherRatios(ratios) {
		return 0, false
	}
	// 应用新的 ratios
	result := priceData.ApplyOtherRatiosToFloat(baseQuota)
	quota, clamp := common.QuotaFromFloatChecked(result)
	noteTaskQuotaClamp(info, clamp)
	return quota, true
}

// noteTaskQuotaClamp records the first quota saturation event onto the task's
// RelayInfo so LogTaskConsumption can surface it on the submit log's
// admin_info. First non-nil clamp wins.
func noteTaskQuotaClamp(info *relaycommon.RelayInfo, clamp *common.QuotaClamp) {
	if clamp == nil || info == nil {
		return
	}
	if info.QuotaClamp == nil {
		info.QuotaClamp = clamp
	}
}

// Customer-facing texts for submission failures whose real cause is ours or
// the provider's. The original error is written to the server log only.
const (
	taskUpstreamUnavailableMessage = "服务暂时不可用，请稍后再试。"
	taskUpstreamBusyMessage        = "上游服务繁忙，请稍后重试。"
	taskUpstreamConnectMessage     = "上游服务连接失败，请稍后重试。"
	taskModelPriceErrorMessage     = "该模型计费配置异常，请联系客服。"
)

// Provider responses that mean our account there cannot pay for the task.
// The phrases match provider text. new-api providers from v1.0.0-rc.43 on
// translate their quota errors (English by default, zh-CN or zh-TW otherwise),
// so all three wordings are listed, as are the 88API wordings ("余额不足",
// "Insufficient balance", "Insufficient token quota").
var (
	upstreamQuotaErrorCodes   = []string{"insufficient_user_quota", "insufficient_quota", "insufficient_balance", "insufficient_credit", "insufficient_credits"}
	upstreamQuotaErrorPhrases = []string{"预扣费额度失败", "额度不足", "額度不足", "余额不足", "餘額不足", "积分不足", "token quota is not enough", "insufficient token quota", "insufficient user quota", "not enough quota to pre-consume", "subscription quota is insufficient", "credit balance is too low", "exceeded your current quota", "insufficient balance", "insufficient credit", "insufficient quota", "spend cap breached"}
)

// A Google Cloud project whose billing account stopped (spent credits, closed
// account) answers 403 with the ErrorInfo reason BILLING_DISABLED. Unlike a
// low balance it does not recover by itself.
const (
	googleBillingDisabledReason = "BILLING_DISABLED"
	googleBillingDisabledPhrase = "requires billing to be enabled"
)

// modelPriceTaskError hides pricing internals (model names, expressions and
// plugin keys) from the customer and from the customer's error log.
func modelPriceTaskError(c *gin.Context, err error) *dto.TaskError {
	logger.LogError(c, "task model pricing error: "+err.Error())
	return service.TaskErrorWrapper(errors.New(taskModelPriceErrorMessage), "model_price_error", http.StatusBadRequest)
}

// taskRequestFailedError hides transport details (proxies, credential
// exchanges, hosts) of a submission that never reached the provider. A plugin
// hook message is already written for customers and stays as it is.
func taskRequestFailedError(c *gin.Context, channelID int, err error) *dto.TaskError {
	var hookErr *jsplugin.HookError
	if errors.As(err, &hookErr) {
		return service.TaskErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}
	logger.LogError(c, fmt.Sprintf("task upstream request failed (channel #%d): %s", channelID, common.LocalLogPreview(err.Error())))
	return service.TaskErrorWrapper(errors.New(taskUpstreamConnectMessage), "do_request_failed", http.StatusInternalServerError)
}

// upstreamTaskSubmitError is the public form of a rejected task submission:
// the provider's error message without its response envelope. Overload and
// gateway failures carry provider internals (HTML pages, key-scoped rate
// limits) and become a generic busy message. An exhausted provider account is
// not the customer's balance: it reads as a temporary outage and is flagged
// so the submission is retried on the group's other channels. localUpload
// reports a multipart submission, whose images were uploaded files.
func upstreamTaskSubmitError(body []byte, statusCode int, localUpload bool) *dto.TaskError {
	message := upstreamTaskErrorText(body)
	billingDisabled := googleBillingDisabled(body, message)
	if billingDisabled || upstreamQuotaExhausted(body, statusCode, message) {
		taskErr := service.TaskErrorWrapper(errors.New(taskUpstreamUnavailableMessage), "upstream_unavailable", http.StatusServiceUnavailable)
		taskErr.UpstreamQuotaExhausted = true
		taskErr.UpstreamBillingDisabled = billingDisabled
		return taskErr
	}
	switch {
	case statusCode == http.StatusTooManyRequests || statusCode >= http.StatusInternalServerError:
		message = taskUpstreamBusyMessage
	case message == "":
		message = fmt.Sprintf("上游任务提交失败（状态码 %d），请稍后重试。", statusCode)
	default:
		if moderated := arkInputModerationMessage(message, localUpload); moderated != "" {
			message = moderated
		} else {
			message = upstreamRequestIDSuffix.ReplaceAllString(message, "")
		}
	}
	return service.TaskErrorWrapper(errors.New(message), "fail_to_fetch_task", statusCode)
}

// Volcengine Ark ends its messages with the provider's request id, which
// identifies the provider account to anyone who reports it there.
var upstreamRequestIDSuffix = regexp.MustCompile(`(?i)[\s.。]*request id:\s*\S*\s*$`)

// Volcengine Ark (Seedance) refuses moderated input when the task is
// submitted, before anything is created or charged:
// "The request failed because the input image 'content[1]' may contain real person."
var arkInputModerationPattern = regexp.MustCompile(`(?i)^the request failed because the input (image|video|audio|text)(?:\s*'content\[\d+\]')* may (contain sensitive information|be related to copyright restrictions|contain real person)`)

// arkInputModerationMessage is the Chinese form of an Ark input moderation
// refusal, or "" for any other message. Gateways with a Seedance asset
// library accept real people from public image URLs, never from uploaded
// files, so a real person in a local upload also names that way out.
func arkInputModerationMessage(message string, localUpload bool) string {
	match := arkInputModerationPattern.FindStringSubmatch(message)
	if match == nil {
		return ""
	}
	media := map[string]string{"image": "参考图片", "video": "参考视频", "audio": "参考音频", "text": "提示词"}[strings.ToLower(match[1])]
	reason := strings.ToLower(match[2])
	cause := "可能包含敏感内容"
	switch reason {
	case "contain real person":
		cause = "可能包含真人或可识别人物"
	case "be related to copyright restrictions":
		cause = "可能涉及版权限制"
	}
	action := "请更换" + media + "后重试。"
	if media == "提示词" {
		action = "请修改提示词后重试。"
	}
	text := media + cause + "，未通过上游内容审核，任务未提交，不扣费。" + action
	if localUpload && media == "参考图片" && reason == "contain real person" {
		text += "本地上传的真人照片无法使用，如需使用真人照片，请改用公网图片网址提交。"
	}
	return text
}

// upstreamTaskErrorText extracts the provider's error message, if any. A New
// API gateway in front of the provider passes the provider's error body on as
// its message string; the provider's own message inside it is the public one.
func upstreamTaskErrorText(body []byte) string {
	envelope := upstreamErrorEnvelope(body)
	if envelope == nil {
		return ""
	}
	var candidates []any
	if nested, ok := envelope["error"].(map[string]any); ok {
		candidates = append(candidates, nested["message"])
	}
	candidates = append(candidates, envelope["error"], envelope["message"], envelope["msg"], envelope["detail"])
	for _, candidate := range candidates {
		message, ok := candidate.(string)
		message = strings.TrimSpace(message)
		if !ok || message == "" {
			continue
		}
		if inner := upstreamTaskErrorText([]byte(message)); inner != "" {
			return inner
		}
		return message
	}
	return ""
}

// upstreamErrorEnvelope returns the provider's JSON error object. Google's
// Interactions API (Vertex Gemini Omni) wraps it in a one-element array:
// [{"error": {...}}].
func upstreamErrorEnvelope(body []byte) map[string]any {
	var envelope map[string]any
	if common.Unmarshal(body, &envelope) == nil {
		return envelope
	}
	var list []map[string]any
	if common.Unmarshal(body, &list) == nil && len(list) > 0 {
		return list[0]
	}
	return nil
}

func upstreamQuotaExhausted(body []byte, statusCode int, message string) bool {
	if statusCode == http.StatusPaymentRequired {
		return true
	}
	if envelope := upstreamErrorEnvelope(body); envelope != nil {
		fields := []any{envelope["code"], envelope["type"]}
		if nested, ok := envelope["error"].(map[string]any); ok {
			fields = append(fields, nested["code"], nested["type"])
		}
		for _, field := range fields {
			if code, ok := field.(string); ok && slices.Contains(upstreamQuotaErrorCodes, strings.ToLower(strings.TrimSpace(code))) {
				return true
			}
		}
	}
	lower := strings.ToLower(message)
	for _, phrase := range upstreamQuotaErrorPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// googleBillingDisabled reports a Google Cloud project whose billing stopped:
// {"error": {"details": [{"reason": "BILLING_DISABLED", ...}]}} or, without
// the details, the provider's sentence.
func googleBillingDisabled(body []byte, message string) bool {
	if strings.Contains(strings.ToLower(message), googleBillingDisabledPhrase) {
		return true
	}
	envelope := upstreamErrorEnvelope(body)
	nested, _ := envelope["error"].(map[string]any)
	details, _ := nested["details"].([]any)
	for _, detail := range details {
		if info, ok := detail.(map[string]any); ok && info["reason"] == googleBillingDisabledReason {
			return true
		}
	}
	return false
}

var fetchRespBuilders = map[int]func(c *gin.Context) (respBody []byte, taskResp *dto.TaskError){
	relayconstant.RelayModeVideoFetchByID: videoFetchByIDRespBodyBuilder,
}

func RelayTaskFetch(c *gin.Context, relayMode int) (taskResp *dto.TaskError) {
	respBuilder, ok := fetchRespBuilders[relayMode]
	if !ok {
		taskResp = service.TaskErrorWrapperLocal(errors.New("invalid_relay_mode"), "invalid_relay_mode", http.StatusBadRequest)
	}

	respBody, taskErr := respBuilder(c)
	if taskErr != nil {
		return taskErr
	}
	if len(respBody) == 0 {
		respBody = []byte("{\"code\":\"success\",\"data\":null}")
	}

	c.Writer.Header().Set("Content-Type", "application/json")
	_, err := io.Copy(c.Writer, bytes.NewBuffer(respBody))
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
		return
	}
	return
}

func videoFetchByIDRespBodyBuilder(c *gin.Context) (respBody []byte, taskResp *dto.TaskError) {
	taskId := c.Param("task_id")
	if taskId == "" {
		taskId = c.GetString("task_id")
	}
	userId := c.GetInt("id")

	originTask, exist, err := model.GetByTaskId(userId, taskId)
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "get_task_failed", http.StatusInternalServerError)
		return
	}
	if !exist || !originTask.ResultRetrievable() {
		taskResp = service.TaskErrorWrapperLocal(errors.New("task_not_exist"), "task_not_exist", http.StatusBadRequest)
		return
	}

	isOpenAIVideoAPI := strings.HasPrefix(
		relayconstant.CanonicalRelayRequestPath(c.Request.URL.Path),
		"/v1/videos/",
	)

	// Result links built on ServerAddress follow the domain the customer called.
	linkCtx := service.WithRequestHost(c.Request.Context(), c.Request.Host)

	// Gemini/Vertex 支持实时查询：用户 fetch 时直接从上游拉取最新状态
	if realtimeResp := tryRealtimeFetch(linkCtx, originTask, isOpenAIVideoAPI); len(realtimeResp) > 0 {
		respBody = realtimeResp
		return
	}

	// OpenAI Video API 格式: 走各 adaptor 的 ConvertToOpenAIVideo
	if isOpenAIVideoAPI {
		// Retrieval only presents existing results; it never renews media or
		// starts a new archive merely because a client polls an old task.
		adaptor := GetTaskAdaptor(originTask.Platform)
		if adaptor == nil {
			// A retired native adaptor is unnecessary for presenting a terminal
			// task already persisted locally. Plugin tasks still require their renderer.
			_, nativeErr := strconv.Atoi(string(originTask.Platform))
			terminal := originTask.Status == model.TaskStatusSuccess || originTask.Status == model.TaskStatusFailure
			pluginTask := originTask.PrivateData.Execution != nil && originTask.PrivateData.Execution.TaskPlugin != nil
			if nativeErr == nil && terminal && !pluginTask {
				video := originTask.ToOpenAIVideo()
				if originTask.Status == model.TaskStatusFailure {
					video.Error = &relaykitdto.OpenAIVideoError{Code: "video_generation_failed", Message: originTask.FailReason}
				}
				respBody, err = common.Marshal(video)
				if err == nil {
					respBody, err = service.PresentPublicTaskVideo(linkCtx, respBody, originTask)
				}
				if err != nil {
					taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				}
				return
			}
			taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("invalid channel id: %d", originTask.ChannelId), "invalid_channel_id", http.StatusBadRequest)
			return
		}
		if converter, ok := adaptor.(channel.OpenAIVideoConverter); ok {
			openAIVideoData, err := converter.ConvertToOpenAIVideo(originTask)
			if err == nil {
				openAIVideoData, err = service.PresentPublicTaskVideo(linkCtx, openAIVideoData, originTask)
			}
			if err != nil {
				taskResp = service.TaskErrorWrapper(err, "convert_to_openai_video_failed", http.StatusInternalServerError)
				return
			}
			respBody = openAIVideoData
			return
		}
		taskResp = service.TaskErrorWrapperLocal(fmt.Errorf("not_implemented:%s", originTask.Platform), "not_implemented", http.StatusNotImplemented)
		return
	}

	// 通用 TaskDto 格式
	publicTask := TaskModel2Dto(originTask)
	publicTask.ResultURL = service.TaskVideoDeliveryURL(linkCtx, originTask)
	HideTaskRouting(publicTask, originTask)
	publicTask.OfficialTaskID = PublicOfficialTaskID(originTask)
	// The raw upstream snapshot identifies the provider; ResultURL is the public deliverable.
	publicTask.Data = nil
	respBody, err = common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: publicTask,
	})
	if err != nil {
		taskResp = service.TaskErrorWrapper(err, "marshal_response_failed", http.StatusInternalServerError)
	}
	return
}

// tryRealtimeFetch 尝试从上游实时拉取 Gemini/Vertex 任务状态。
// 仅当渠道类型为 Gemini 或 Vertex 时触发；其他渠道或出错时返回 nil。
// 当非 OpenAI Video API 时，还会构建自定义格式的响应体。
func tryRealtimeFetch(ctx context.Context, task *model.Task, isOpenAIVideoAPI bool) []byte {
	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		return nil
	}
	channelModel, err := model.GetChannelById(task.ChannelId, true)
	if err != nil {
		return nil
	}
	if channelModel.Type != constant.ChannelTypeVertexAi && channelModel.Type != constant.ChannelTypeGemini {
		return nil
	}

	baseURL := constant.GetChannelBaseURL(channelModel.Type)
	if channelModel.GetBaseURL() != "" {
		baseURL = channelModel.GetBaseURL()
	}
	proxy := channelModel.GetSetting().Proxy
	adaptor := GetTaskAdaptor(constant.TaskPlatform(strconv.Itoa(channelModel.Type)))
	if adaptor == nil {
		return nil
	}
	adaptor.Init(&relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{
		ChannelType:     channelModel.Type,
		ChannelId:       channelModel.Id,
		ChannelBaseUrl:  baseURL,
		ApiKey:          channelModel.Key,
		ChannelSetting:  channelModel.GetSetting(),
		HeadersOverride: channelModel.GetHeaderOverride(),
	}})

	key := channelModel.Key
	if task.PrivateData.Key != "" {
		key = task.PrivateData.Key
	}
	resp, err := adaptor.FetchTask(baseURL, key, task, proxy)
	if err != nil || resp == nil {
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil
	}

	ti, err := adaptor.ParseTaskResult(task, resp, body)
	if err != nil || ti == nil {
		return nil
	}

	if err := service.FinalizeVideoTaskResult(ctx, adaptor, task, ti, body); err != nil {
		logger.LogError(ctx, fmt.Sprintf("Realtime task finalization failed for task %s: %v", task.TaskID, err))
		return nil
	}

	// OpenAI Video API 由调用者的 ConvertToOpenAIVideo 分支处理
	if isOpenAIVideoAPI {
		return nil
	}

	// 非 OpenAI Video API: 构建自定义格式响应
	format := detectVideoFormat(body)
	out := map[string]any{
		"error":    nil,
		"format":   format,
		"metadata": nil,
		"status":   mapTaskStatusToSimple(task.Status),
		"task_id":  task.TaskID,
		"url":      service.TaskVideoDeliveryURL(ctx, task),
	}
	respBody, _ := common.Marshal(dto.TaskResponse[any]{
		Code: "success",
		Data: out,
	})
	return respBody
}

// detectVideoFormat 从 Gemini/Vertex 原始响应中探测视频格式
func detectVideoFormat(rawBody []byte) string {
	var raw map[string]any
	if err := common.Unmarshal(rawBody, &raw); err != nil {
		return "mp4"
	}
	respObj, ok := raw["response"].(map[string]any)
	if !ok {
		return "mp4"
	}
	vids, ok := respObj["videos"].([]any)
	if !ok || len(vids) == 0 {
		return "mp4"
	}
	v0, ok := vids[0].(map[string]any)
	if !ok {
		return "mp4"
	}
	mt, ok := v0["mimeType"].(string)
	if !ok || mt == "" || strings.Contains(mt, "mp4") {
		return "mp4"
	}
	return mt
}

// mapTaskStatusToSimple 将内部 TaskStatus 映射为简化状态字符串
func mapTaskStatusToSimple(status model.TaskStatus) string {
	switch status {
	case model.TaskStatusSuccess:
		return "succeeded"
	case model.TaskStatusFailure:
		return "failed"
	case model.TaskStatusQueued, model.TaskStatusSubmitted:
		return "queued"
	default:
		return "processing"
	}
}

// PublicOfficialTaskID is the model platform's own task ID that the task's
// plugin declares public, or "".
func PublicOfficialTaskID(task *model.Task) string {
	if task == nil {
		return ""
	}
	provider, ok := GetTaskAdaptor(task.Platform).(channel.TaskOfficialIDProvider)
	if !ok {
		return ""
	}
	return provider.OfficialTaskID(task)
}

// TaskDeclaresOfficialID reports whether the platform's plugin publishes the
// model platform's own task ID.
func TaskDeclaresOfficialID(platform constant.TaskPlatform) bool {
	provider, ok := GetTaskAdaptor(platform).(channel.TaskOfficialIDProvider)
	return ok && provider.DeclaresOfficialTaskID()
}

// HideTaskRouting removes what identifies the serving upstream from a task
// shown to its owner: plugin keys name the provider, so only Suno keeps its
// platform (the dashboard renders its audio clips from it); a channel-mapped
// model name can be the provider's internal model, so the owner sees the model
// they requested, as in their consume logs.
func HideTaskRouting(item *dto.TaskDto, task *model.Task) {
	if item.Platform != string(constant.TaskPlatformSuno) {
		item.Platform = ""
	}
	item.ChannelId = 0
	item.ChannelName = ""
	properties := task.Properties
	if properties.OriginModelName != "" {
		properties.UpstreamModelName = properties.OriginModelName
	}
	properties.OriginModelName = ""
	item.Properties = properties
}

func TaskModel2Dto(task *model.Task) *dto.TaskDto {
	return &dto.TaskDto{
		ID:            task.ID,
		CreatedAt:     task.CreatedAt,
		UpdatedAt:     task.UpdatedAt,
		TaskID:        task.TaskID,
		Platform:      string(task.Platform),
		UserId:        task.UserId,
		Group:         task.Group,
		ChannelId:     task.ChannelId,
		ChannelName:   task.ChannelName,
		Quota:         task.Quota,
		BillingSource: task.PrivateData.BillingSource,
		Action:        constant.NormalizeTaskAction(task.Action),
		Status:        string(task.Status),
		FailReason:    task.FailReason,
		ResultURL:     task.GetResultURL(),
		SubmitTime:    task.SubmitTime,
		StartTime:     task.StartTime,
		FinishTime:    task.FinishTime,
		Progress:      task.Progress,
		Properties:    task.Properties,
		Username:      task.Username,
		Data:          task.Data,
	}
}
