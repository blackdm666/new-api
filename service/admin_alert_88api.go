package service

import (
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

// 88API: the root user is emailed when an administrator (never the root user)
// performs a sensitive operation. The audit log is the single source: every
// management write is recorded there, so a new management endpoint is covered
// without touching this file. Operations are sensitive unless listed as
// routine below, which keeps an unclassified endpoint on the safe side.

const (
	AdminSensitiveAlertEmailCategory = "admin_sensitive_alert"

	adminAlertKindOperation = "operation"
	adminAlertKindDenied    = "denied"
	adminAlertKindLogin     = "login"

	adminAlertDeniedWindowSeconds = 600
	adminAlertLoginLookbackDays   = 30
)

// adminRoutineAuditActions are day-to-day management actions that do not move
// money, expose a secret, or change an account.
var adminRoutineAuditActions = []string{
	"channel.status_update", "channel.status_update_batch",
	"channel.tag_enable", "channel.tag_disable", "channel.tag_edit", "channel.tag_batch_set",
	"channel.priority_reorder", "channel.used_quota_reset", "channel.upstream_apply", "channel.upstream_apply_all", "channel.upstream_detect_all",
	"model.create", "model.update", "model.delete", "model.delete_batch", "model.pin",
	"model.metadata.sync", "model.sync_upstream",
	"vendor.create", "vendor.update", "vendor.delete", "vendor.metadata.save", "vendor.metadata.delete",
	"prefill_group.create", "prefill_group.update", "prefill_group.delete",
	"invoice.notification.resend", "invoice.notification.retry", "invoice.cleanup.retry",
	"invoice.storage.test", "invoice.wechat.test",
}

// adminRoutineAuditRoutes classify writes that the audit fallback records as
// "generic" because their handler has no dedicated action.
var adminRoutineAuditRoutes = []string{
	"POST /api/channel/fetch_models",
	"POST /api/channel/:id/balance_query/test",
	"POST /api/user/topup/receipt/send",
	"PUT /api/invoice/admin/requests/:id/status",
	"POST /api/invoice/admin/requests/:id/files",
	"DELETE /api/invoice/admin/requests/:id/files/:file_id",
}

// adminRoutineChannelFields are the channel.update fields an administrator
// changes while tuning routing. They stay in the audit log without an email.
var adminRoutineChannelFields = []string{"models", "group", "priority", "weight"}

// adminAlertActionLabels name an operation. Balance, user and channel edits
// have their own wording in adminAlertHeadline and only use the label as the
// fallback when the audit entry lacks details.
var adminAlertActionLabels = map[string]string{
	"user.quota_add":                    "增加用户余额",
	"user.quota_subtract":               "减少用户余额",
	"user.quota_override":               "覆盖用户余额",
	"user.topup_complete":               "手动补单",
	"user.create":                       "新建用户",
	"user.update":                       "修改用户",
	"user.delete":                       "删除用户",
	"user.manage":                       "管理用户状态或角色",
	"user.reset_passkey":                "重置用户通行密钥",
	"user.2fa_disable":                  "关闭用户两步验证",
	"user.binding_clear":                "清除用户第三方绑定",
	"user.oauth_unbind":                 "解除用户 OAuth 绑定",
	"redemption.create":                 "生成兑换码",
	"redemption.update":                 "编辑兑换码",
	"redemption.delete":                 "删除兑换码",
	"redemption.delete_batch":           "批量删除兑换码",
	"redemption.delete_invalid":         "清理失效兑换码",
	"subscription.plan_create":          "新建订阅套餐",
	"subscription.plan_update":          "编辑订阅套餐",
	"subscription.bind":                 "给用户绑定订阅",
	"subscription.plan_reset":           "重置套餐下的订阅",
	"subscription.user_plan_reset":      "重置用户订阅",
	"channel.create":                    "新建渠道",
	"channel.update":                    "修改渠道",
	"channel.delete":                    "删除渠道",
	"channel.delete_batch":              "批量删除渠道",
	"channel.delete_disabled":           "删除全部已禁用渠道",
	"channel.copy":                      "复制出新渠道",
	"channel.key_view":                  "查看渠道密钥",
	"channel.balance_token_view":        "查看渠道余额查询凭据",
	"channel.multi_key_manage":          "管理渠道多密钥",
	"invoice.request.purge":             "彻底清除发票申请",
	"invoice.orphans.cleanup":           "清理无主的发票文件",
	"affiliate.transfer.review":         "审核佣金转余额",
	"affiliate.transfer.ignore":         "忽略佣金转余额申请",
	"affiliate.commission.review":       "审核佣金",
	"affiliate.promoter.upgrade":        "升级推广人",
	"affiliate.promoter.upgrade.ignore": "忽略推广人升级",
	"affiliate.notification.retry":      "重发推广通知",
	"deployment.create":                 "新建模型部署",
	"deployment.update":                 "修改模型部署",
	"deployment.delete":                 "删除模型部署",
	"access_token.generate":             "给自己生成访问令牌",
	"access_token.update":               "修改自己访问令牌的权限",
}

// adminAlertRouteLabels name writes recorded as "generic": endpoints without a
// dedicated action, and refused attempts, which never reach the handler's own
// audit call.
var adminAlertRouteLabels = map[string]string{
	"POST /api/user/":                                                "新建用户",
	"PUT /api/user/":                                                 "修改用户",
	"DELETE /api/user/:id":                                           "删除用户",
	"POST /api/user/manage":                                          "管理用户（停用、启用、删除、改角色或改余额）",
	"DELETE /api/user/:id/2fa":                                       "关闭用户两步验证",
	"DELETE /api/user/:id/bindings/:binding_type":                    "清除用户第三方绑定",
	"POST /api/channel/":                                             "新建渠道",
	"PUT /api/channel/":                                              "修改渠道",
	"DELETE /api/channel/:id":                                        "删除渠道",
	"DELETE /api/channel/disabled":                                   "删除全部已禁用渠道",
	"POST /api/channel/batch":                                        "批量删除渠道",
	"POST /api/channel/copy/:id":                                     "复制渠道",
	"POST /api/channel/fix":                                          "重建渠道的模型路由表",
	"POST /api/channel/multi_key/manage":                             "管理渠道多密钥",
	"POST /api/channel/priority/reorder":                             "拖动调整渠道优先级",
	"PUT /api/channel/tag":                                           "按标签批量修改渠道",
	"POST /api/channel/:id/key":                                      "查看渠道密钥",
	"POST /api/channel/:id/balance_query/token":                      "查看渠道余额查询凭据",
	"POST /api/channel/:id/status":                                   "启用或停用渠道",
	"POST /api/channel/status/batch":                                 "批量启用或停用渠道",
	"POST /api/channel/:id/codex/refresh":                            "刷新 Codex 渠道凭据",
	"POST /api/channel/:id/codex/usage/reset":                        "重置 Codex 渠道用量",
	"POST /api/channel/ollama/pull":                                  "在 Ollama 渠道下载模型",
	"POST /api/channel/ollama/pull/stream":                           "在 Ollama 渠道下载模型",
	"DELETE /api/channel/ollama/delete":                              "删除 Ollama 渠道的模型",
	"POST /api/channel/upstream_updates/apply":                       "应用渠道的模型更新",
	"POST /api/channel/upstream_updates/apply_all":                   "应用全部渠道的模型更新",
	"POST /api/channel/upstream_updates/detect":                      "检测渠道的模型更新",
	"POST /api/redemption/":                                          "生成兑换码",
	"PATCH /api/subscription/admin/plans/:id":                        "上架或下架订阅套餐",
	"POST /api/subscription/admin/plans/:id/subscriptions/reset":     "重置套餐下的订阅",
	"POST /api/subscription/admin/users/:id/subscriptions":           "给用户开通订阅",
	"POST /api/subscription/admin/users/:id/subscriptions/reset":     "重置用户订阅",
	"POST /api/subscription/admin/user_subscriptions/:id/invalidate": "作废用户订阅",
	"DELETE /api/subscription/admin/user_subscriptions/:id":          "删除用户订阅",
	"DELETE /api/invoice/admin/requests/:id":                         "彻底清除发票申请",
	"POST /api/invoice/admin/maintenance/reconcile":                  "核对发票文件存储",
	"POST /api/invoice/admin/maintenance/orphans/cleanup":            "清理无主的发票文件",
	"POST /api/affiliate/admin/transfers/:id/approve":                "通过佣金转余额",
	"POST /api/affiliate/admin/transfers/:id/reject":                 "驳回佣金转余额",
	"POST /api/affiliate/admin/transfers/:id/ignore":                 "忽略佣金转余额申请",
	"POST /api/affiliate/admin/transfers/:id/risk":                   "重新评估佣金转余额的自邀评分",
	"POST /api/affiliate/admin/inviters/:id/risk":                    "重新评估推广人的自邀评分",
	"POST /api/affiliate/admin/commissions/:id/approve":              "通过佣金",
	"POST /api/affiliate/admin/commissions/:id/reject":               "驳回佣金",
	"POST /api/affiliate/admin/upgrade-candidates/:id/approve":       "升级推广人",
	"POST /api/affiliate/admin/upgrade-candidates/:id/ignore":        "忽略推广人升级",
	"POST /api/vendors/operations":                                   "合并或批量处理供应商",
	"POST /api/vendors/operations/preview":                           "预览供应商批量处理",
	"POST /api/models/delete":                                        "批量删除模型资料",
	"POST /api/models/pin":                                           "置顶模型",
	"PUT /api/deployments/:id/name":                                  "给模型部署改名",
	"POST /api/deployments/:id/extend":                               "延长模型部署",
	"POST /api/deployments/price-estimation":                         "估算模型部署价格",
	"POST /api/deployments/test-connection":                          "测试模型部署连接",
	"POST /api/deployments/settings/test-connection":                 "测试模型部署连接",
}

// adminAlertParamLabels is an allowlist: only these audit parameters reach the
// email, so a parameter added to an audit record later is never mailed blindly.
var adminAlertParamLabels = []struct{ key, label string }{
	{"target_user_id", "用户 ID"},
	{"user_id", "用户 ID"},
	{"inviter_id", "推广人 ID"},
	{"target_username", "用户名"},
	{"username", "用户名"},
	{"id", "对象 ID"},
	{"sourceId", "来源渠道 ID"},
	{"name", "名称"},
	{"type", "渠道类型"},
	{"approved", "审核结果"},
	{"group", "升级到"},
	{"amount_cents", "金额"},
	{"risk_score", "自邀评分"},
	{"reason", "原因"},
	{"note", "备注"},
	{"role", "角色"},
	{"trade_no", "订单号"},
	{"money", "订单金额"},
	{"count", "数量"},
	{"quota", "每个额度"},
	{"plan_id", "套餐 ID"},
	{"plan_title", "套餐"},
	{"invoice_id", "发票申请 ID"},
	{"transfer_id", "转余额申请 ID"},
	{"commission_id", "佣金 ID"},
	{"bindingType", "绑定类型"},
	{"action", "动作"},
}

var adminAlertUserActions = map[string]string{
	"disable": "停用", "enable": "启用", "delete": "删除", "promote": "提升为管理员", "demote": "取消管理员",
}

var adminAlertVerificationLabels = map[string]string{
	VerificationMethodTwoFA: "动态口令", VerificationMethodPasskey: "通行密钥", VerificationMethodPassword: "密码", VerificationMethodOAuth: "第三方账号",
}

var adminAlertFailureReasons = map[string]string{
	"permission_denied":    "没有权限",
	"verification_failed":  "没有通过二次验证",
	"invalid_parameters":   "参数不正确",
	"target_not_found":     "用户不存在",
	"quota_limit_exceeded": "超过余额上限",
	"database_error":       "数据库出错",
}

// adminAlertChannelFields name the channel fields of a ChannelChange. A
// setting without an entry is shown under its own key.
var adminAlertChannelFields = map[string]string{
	"name": "名称", "type": "类型", "base_url": "接口地址", "key": "密钥", "multi_key_mode": "多密钥模式",
	"models": "模型", "group": "分组", "priority": "优先级", "weight": "权重", "auto_ban": "自动禁用",
	"model_mapping": "模型映射", "status_code_mapping": "状态码映射", "param_override": "参数覆盖", "header_override": "请求头覆盖",
	"openai_organization": "OpenAI 组织", "other": "部署区域或版本", "other_info": "其他信息", "test_model": "测试模型", "tag": "标签", "remark": "备注",
	"setting": "渠道设置", "settings": "渠道设置",
	"setting.proxy": "代理", "setting.force_format": "强制格式化", "setting.thinking_to_content": "思考内容转正文",
	"setting.pass_through_body_enabled": "透传请求体", "setting.responses_websocket_enabled": "Responses WebSocket",
	"setting.system_prompt": "系统提示词", "setting.system_prompt_override": "系统提示词覆盖",
	"setting.task_plugin_key": "任务插件", "setting.task_extend_plugin_keys": "扩展任务插件",
	"setting.http_protocol": "HTTP 协议", "setting.http2_connection_shards": "HTTP/2 连接分片",
	"setting.tls_insecure_skip_verify": "跳过证书校验", "setting.force_upstream_stream": "强制流式",
	"settings.balance_query": "余额查询", "settings.advanced_custom": "高级自定义路由", "settings.tool_loss_policy": "工具转换策略",
	"settings.claude_thinking_compat_mode": "Claude 思考兼容", "settings.claude_beta_query": "Claude beta 查询参数",
	"settings.allow_service_tier": "透传 service_tier", "settings.allow_speed": "透传 speed", "settings.allow_inference_geo": "透传 inference_geo",
	"settings.allow_safety_identifier": "透传 safety_identifier", "settings.disable_store": "禁止透传 store",
	"settings.upstream_model_update_check_enabled": "检测模型更新", "settings.upstream_model_update_auto_sync_enabled": "自动同步模型",
	"settings.vertex_key_type": "Vertex 密钥类型", "settings.vertex_project_id": "Vertex 项目", "settings.aws_key_type": "AWS 密钥类型", "settings.aws_api_type": "AWS 接口类型",
}

// StartAdminSensitiveAlerts subscribes to the audit log. It runs on every node
// because an administrator's request can land on any of them; the email queue
// de-duplicates by audit event.
func StartAdminSensitiveAlerts() {
	model.AuditLogObserver = func(entry model.AuditLog) {
		if !common.AdminSensitiveAlertEnabled || entry.ActorRole != common.RoleAdminUser {
			return
		}
		gopool.Go(func() { notifyRootOfAdminAudit(entry) })
	}
}

// AdminAuditAlertKind classifies an audit entry written by an administrator.
// It returns "" when the entry needs no email. A sign-in is reported as
// adminAlertKindLogin; the caller still decides whether its IP is new.
func AdminAuditAlertKind(entry model.AuditLog) string {
	if entry.ActorRole != common.RoleAdminUser {
		return ""
	}
	switch entry.Category {
	case model.AuditCategoryLogin:
		if entry.Action == "login" && entry.Success {
			return adminAlertKindLogin
		}
		return ""
	case model.AuditCategorySecurity:
		if entry.Success && (entry.Action == "access_token.generate" || entry.Action == "access_token.update") {
			return adminAlertKindOperation
		}
		return ""
	case model.AuditCategoryOperation:
	default:
		return ""
	}
	if slices.Contains(adminRoutineAuditActions, entry.Action) {
		return ""
	}
	if entry.Action == "generic" && slices.Contains(adminRoutineAuditRoutes, entry.Method+" "+entry.Route) {
		return ""
	}
	if !entry.Success {
		return adminAlertKindDenied
	}
	if entry.Action == "channel.update" && channelUpdateIsRoutine(entry) {
		return ""
	}
	// The user editor saves the whole form, so user.update is also written when
	// nothing sensitive changed. Only a group change, a password reset, a new
	// permission matrix or a new inviter is worth an email.
	if entry.Action == "user.update" && entry.Other.Op != nil {
		params := entry.Other.Op.Params
		_, groupChanged := params["group_to"]
		_, inviterChanged := params["inviter_id"]
		if !groupChanged && !inviterChanged && params["password_reset"] != true && params["admin_permissions_updated"] != true {
			return ""
		}
	}
	return adminAlertKindOperation
}

// channelUpdateIsRoutine is false when the audit entry does not list its
// changes, so an edit recorded without details is still reported.
func channelUpdateIsRoutine(entry model.AuditLog) bool {
	if entry.Other.Op == nil {
		return false
	}
	changes, ok := entry.Other.Op.Params["changes"].([]ChannelChange)
	if !ok {
		return false
	}
	return !slices.ContainsFunc(changes, func(change ChannelChange) bool {
		return !slices.Contains(adminRoutineChannelFields, change.Field)
	})
}

// adminAlertRow is one line of the change table. From and To are shown side by
// side; a line without a previous value only sets To.
type adminAlertRow struct {
	Label, From, To string
}

func (row adminAlertRow) sentence() string {
	if row.From == "" {
		return row.Label + row.To
	}
	return row.Label + " " + row.From + " → " + row.To
}

// adminAlertHeadline says what was done in one sentence, without the operator,
// and returns the lines of the change table.
func adminAlertHeadline(entry model.AuditLog) (string, []adminAlertRow) {
	params := model.AuditFields{}
	if entry.Other.Op != nil {
		params = entry.Other.Op.Params
	}
	param := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := params[key]; ok && value != nil && fmt.Sprint(value) != "" {
				return fmt.Sprint(value)
			}
		}
		return ""
	}
	user := "用户 " + param("target_user_id", "id")
	if name := param("target_username", "username"); name != "" {
		user = fmt.Sprintf("%s (%s)", name, param("target_user_id", "id"))
	}
	channel := "渠道 " + param("id")
	if name := param("name"); name != "" {
		channel = fmt.Sprintf("渠道「%s」", name)
		if id := param("id"); id != "" {
			channel += "(" + id + ")"
		}
	}

	switch entry.Action {
	case "user.quota_add", "user.quota_subtract", "user.quota_override":
		amount := adminAlertAmount(params["requested_quota"])
		if amount == "" {
			break
		}
		before, after := adminAlertAmount(params["from"]), adminAlertAmount(params["to"])
		// The name alone keeps the subject short; the table adds the ID.
		target := param("target_username")
		if target == "" {
			target = user
		}
		headline := fmt.Sprintf("给 %s 加余额 %s", target, amount)
		switch entry.Action {
		case "user.quota_subtract":
			headline = fmt.Sprintf("扣 %s 的余额 %s", target, amount)
		case "user.quota_override":
			headline = fmt.Sprintf("把 %s 的余额改成 %s", target, amount)
		}
		if before == "" || after == "" {
			return headline, nil
		}
		return fmt.Sprintf("%s（%s → %s）", headline, before, after), []adminAlertRow{{"用户", "", user}, {"余额", before, after}}
	case "user.update":
		var rows []adminAlertRow
		if _, ok := params["group_to"]; ok {
			rows = append(rows, adminAlertRow{"分组", orEmpty(param("group_from")), orEmpty(param("group_to"))})
		}
		if _, ok := params["inviter_id"]; ok {
			inviter := func(key string) string {
				if id := param(key); id != "" && id != "0" {
					return "用户 " + id
				}
				return "无"
			}
			rows = append(rows, adminAlertRow{"邀请人", inviter("previous_inviter_id"), inviter("inviter_id")})
		}
		if params["password_reset"] == true {
			rows = append(rows, adminAlertRow{Label: "密码", To: "已重置"})
		}
		if params["admin_permissions_updated"] == true {
			rows = append(rows, adminAlertRow{Label: "管理员权限", To: "已修改"})
		}
		if len(rows) > 0 {
			return adminAlertEditSentence("用户 "+strings.TrimPrefix(user, "用户 "), rows), rows
		}
	case "user.manage":
		switch action := param("action"); action {
		case "promote", "demote":
			return fmt.Sprintf("把 %s %s", user, adminAlertUserActions[action]), nil
		case "disable", "enable", "delete":
			return adminAlertUserActions[action] + "用户 " + strings.TrimPrefix(user, "用户 "), nil
		}
	case "channel.update":
		changes, _ := params["changes"].([]ChannelChange)
		if len(changes) > 0 {
			rows := make([]adminAlertRow, 0, len(changes))
			for _, change := range changes {
				rows = append(rows, adminAlertChannelRow(change))
			}
			return adminAlertEditSentence(channel, rows), rows
		}
	case "affiliate.transfer.review", "affiliate.transfer.ignore":
		verb := "忽略"
		if entry.Action == "affiliate.transfer.review" {
			verb = "驳回"
			if params["approved"] == true {
				verb = "通过"
			}
		}
		return fmt.Sprintf("%s用户 %s 的佣金转余额 %s", verb, param("user_id"), adminAlertCents(params["amount_cents"])), adminAlertParamRows(params, "user_id", "amount_cents", "approved")
	case "affiliate.promoter.upgrade":
		return fmt.Sprintf("把推广人 %s 升级为「%s」", param("inviter_id"), param("group")), nil
	case "redemption.create":
		return fmt.Sprintf("生成 %s 个兑换码，每个 %s", param("count"), tidyAmount(param("quota"))), adminAlertParamRows(params, "count", "quota")
	case "login":
		return "从新 IP " + entry.Ip + " 登录后台", nil
	}

	headline := adminAlertActionLabels[entry.Action]
	if entry.Action == "generic" {
		headline = adminAlertRouteLabels[entry.Method+" "+entry.Route]
	}
	if headline == "" {
		headline = fmt.Sprintf("执行了还没有中文说明的操作 %s（%s %s）", entry.Action, entry.Method, entry.Route)
	}
	// Name the target in the sentence; the table then lists the rest.
	switch {
	case param("trade_no") != "":
		return headline + "：订单 " + param("trade_no"), adminAlertParamRows(params, "trade_no")
	case strings.HasPrefix(entry.Action, "channel.") && (param("name") != "" || param("id") != ""):
		if verb, ok := strings.CutSuffix(headline, "渠道"); ok {
			return verb + channel, adminAlertParamRows(params, "id", "name")
		}
		return headline + "：" + channel, adminAlertParamRows(params, "id", "name")
	case strings.HasPrefix(entry.Action, "user.") && param("target_user_id", "id") != "":
		return headline + "：" + user, adminAlertParamRows(params, "id", "target_user_id", "username", "target_username")
	case param("name") != "":
		return headline + "「" + param("name") + "」", adminAlertParamRows(params, "name")
	case entry.Other.AuditInfo != nil && entry.Other.AuditInfo.Params["id"] != "":
		headline += "（对象 ID " + entry.Other.AuditInfo.Params["id"] + "）"
	}
	return headline, adminAlertParamRows(params)
}

func adminAlertEditSentence(target string, rows []adminAlertRow) string {
	const shown = 3
	sentences := make([]string, 0, shown)
	plainValues := true
	for _, row := range rows[:min(len(rows), shown)] {
		sentences = append(sentences, row.sentence())
		plainValues = plainValues && row.From != ""
	}
	edits := strings.Join(sentences, "，")
	if len(rows) > shown {
		edits += fmt.Sprintf(" 等 %d 项", len(rows))
	}
	if plainValues {
		return "把" + target + " " + edits
	}
	return "修改" + target + "：" + edits
}

func adminAlertChannelRow(change ChannelChange) adminAlertRow {
	row := adminAlertRow{Label: adminAlertChannelFields[change.Field]}
	if row.Label == "" {
		row.Label = change.Field
	}
	value := func(value any) string {
		switch typed := value.(type) {
		case bool:
			if typed {
				return "开"
			}
			return "关"
		case int:
			if change.Field == "type" {
				return constant.GetChannelTypeName(typed)
			}
		}
		return orEmpty(fmt.Sprint(value))
	}
	switch {
	case change.From != nil || change.To != nil:
		row.From, row.To = value(change.From), value(change.To)
	case change.Field == "key":
		row.To = "已更换"
	case len(change.Added) == 0 && len(change.Removed) == 0:
		row.To = "已修改"
	default:
		var parts []string
		if len(change.Added) > 0 {
			parts = append(parts, "增加 "+adminAlertList(change.Added))
		}
		if len(change.Removed) > 0 {
			parts = append(parts, "去掉 "+adminAlertList(change.Removed))
		}
		row.To = strings.Join(parts, "；")
	}
	return row
}

func adminAlertList(items []string) string {
	const shown = 10
	if len(items) <= shown {
		return strings.Join(items, "、")
	}
	return fmt.Sprintf("%s 等 %d 个", strings.Join(items[:shown], "、"), len(items))
}

// adminAlertParamRows lists the allowlisted parameters the sentence has not
// already mentioned.
func adminAlertParamRows(params model.AuditFields, mentioned ...string) []adminAlertRow {
	var rows []adminAlertRow
	for _, param := range adminAlertParamLabels {
		value, ok := params[param.key]
		if !ok || slices.Contains(mentioned, param.key) || value == nil || fmt.Sprint(value) == "" {
			continue
		}
		text := fmt.Sprint(value)
		switch param.key {
		case "type":
			if channelType, isInt := value.(int); isInt {
				text = constant.GetChannelTypeName(channelType)
			}
		case "amount_cents":
			text = adminAlertCents(value)
		case "quota":
			text = tidyAmount(text)
		case "approved":
			text = "驳回"
			if value == true {
				text = "通过"
			}
		case "role":
			switch value {
			case common.RoleCommonUser:
				text = "普通用户"
			case common.RoleAdminUser:
				text = "管理员"
			}
		}
		rows = append(rows, adminAlertRow{Label: param.label, To: text})
	}
	return rows
}

func orEmpty(value string) string {
	if value == "" {
		return "（空）"
	}
	return value
}

func adminAlertAmount(quota any) string {
	value, ok := quota.(int)
	if !ok {
		return ""
	}
	return tidyAmount(logger.FormatQuota(value))
}

func adminAlertCents(cents any) string {
	value, err := strconv.ParseInt(fmt.Sprint(cents), 10, 64)
	if err != nil {
		return ""
	}
	return tidyAmount(fmt.Sprintf("¥%.2f", float64(value)/100))
}

// tidyAmount turns "¥5000.000000" into "¥5,000" and "¥9436.045038" into
// "¥9,436.05". An amount below one cent keeps its precision.
func tidyAmount(amount string) string {
	start := strings.IndexAny(amount, "-0123456789")
	if start < 0 {
		return amount
	}
	value, err := strconv.ParseFloat(amount[start:], 64)
	if err != nil {
		return amount
	}
	sign := ""
	if value < 0 {
		sign, value = "-", -value
	}
	precision := 2
	if value > 0 && value < 0.01 {
		precision = 6
	}
	whole, fraction, _ := strings.Cut(strconv.FormatFloat(value, 'f', precision, 64), ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if strings.Trim(fraction, "0") != "" {
		whole += "." + fraction
	}
	return sign + amount[:start] + whole
}

// BuildAdminAuditAlertEmail renders the subject and HTML body for one entry.
// The subject is the whole story: who did what to whom, with the old and new
// value where the audit log has them.
func BuildAdminAuditAlertEmail(entry model.AuditLog, kind string) (subject string, body string) {
	headline, rows := adminAlertHeadline(entry)
	if kind == adminAlertKindDenied {
		reason := fmt.Sprintf("HTTP %d", entry.Status)
		switch {
		case entry.Status == http.StatusForbidden || entry.Status == http.StatusUnauthorized:
			reason = "没有权限或没有通过二次验证"
		case entry.Status < http.StatusBadRequest:
			reason = "系统没有执行" // refused by the handler, which answers 200 with success=false
		}
		if entry.Other.Op != nil {
			if label := adminAlertFailureReasons[fmt.Sprint(entry.Other.Op.Params["failure_reason"])]; label != "" {
				reason = label
			}
		}
		headline = fmt.Sprintf("操作没有成功：%s（%s）", headline, reason)
	}
	// Names come from user input: keep the subject on one line.
	headline = strings.Join(strings.Fields(headline), " ")
	subject = entry.Username + " " + headline
	const subjectLimit = 120
	if runes := []rune(subject); len(runes) > subjectLimit {
		subject = string(runes[:subjectLimit-1]) + "…"
	}

	authMethod := "浏览器登录"
	if entry.AuthMethod == "access_token" {
		authMethod = "访问令牌"
	}
	context := []string{
		fmt.Sprintf("%s（ID %d，管理员）", entry.Username, entry.UserId),
		time.Unix(entry.CreatedAt, 0).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05") + " 北京时间",
		"IP " + entry.Ip,
		authMethod,
	}
	if entry.Other.Op != nil {
		if method := adminAlertVerificationLabels[fmt.Sprint(entry.Other.Op.Params["verification_method"])]; method != "" {
			context = append(context, "已用"+method+"二次验证")
		}
	}
	notes := []string{"不是你安排的？请立即停用这个管理员账号，并检查它的访问令牌。"}
	switch kind {
	case adminAlertKindDenied:
		notes = append(notes, fmt.Sprintf("同一个人 %d 分钟内的其他失败不再单独通知，可以在审计日志里看。", adminAlertDeniedWindowSeconds/60))
	case adminAlertKindLogin:
		notes = append(notes, fmt.Sprintf("这个账号近 %d 天没有从这个 IP 登录过。", adminAlertLoginLookbackDays))
	}

	const cell = "border:1px solid #ddd;padding:6px 12px;text-align:left"
	var builder strings.Builder
	fmt.Fprintf(&builder, `<p style="font-size:17px;font-weight:600;line-height:1.6;margin:0 0 12px">%s</p>`, html.EscapeString(entry.Username+" "+headline))
	if len(rows) > 0 {
		compared := slices.ContainsFunc(rows, func(row adminAlertRow) bool { return row.From != "" })
		builder.WriteString(`<table style="border-collapse:collapse;margin:0 0 12px">`)
		if compared {
			fmt.Fprintf(&builder, `<tr style="color:#888"><th style="%[1]s">项目</th><th style="%[1]s">原来</th><th style="%[1]s">现在</th></tr>`, cell)
		}
		for _, row := range rows {
			fmt.Fprintf(&builder, `<tr><td style="%s;white-space:nowrap">%s</td>`, cell, html.EscapeString(row.Label))
			if row.From != "" {
				fmt.Fprintf(&builder, `<td style="%[1]s">%[2]s</td><td style="%[1]s"><b>%[3]s</b></td></tr>`, cell, html.EscapeString(row.From), html.EscapeString(row.To))
				continue
			}
			span := ""
			if compared {
				span = ` colspan="2"`
			}
			fmt.Fprintf(&builder, `<td%s style="%s">%s</td></tr>`, span, cell, html.EscapeString(row.To))
		}
		builder.WriteString("</table>")
	}
	fmt.Fprintf(&builder, `<p style="color:#888;font-size:13px;line-height:1.7;margin:0 0 12px">%s</p>`, html.EscapeString(strings.Join(context, " · ")))
	fmt.Fprintf(&builder, `<p style="margin:0 0 12px">%s</p>`, html.EscapeString(strings.Join(notes, "")))
	fmt.Fprintf(&builder, `<p style="color:#aaa;font-size:12px;margin:0">审计编号 %s · %s</p>`, html.EscapeString(entry.EventId), html.EscapeString(entry.Method+" "+entry.Route))
	return subject, builder.String()
}

func notifyRootOfAdminAudit(entry model.AuditLog) {
	kind := AdminAuditAlertKind(entry)
	if kind == "" {
		return
	}
	if kind == adminAlertKindLogin {
		since := entry.CreatedAt - adminAlertLoginLookbackDays*86400
		seen, err := model.AdminLoginIPSeen(entry.UserId, entry.Ip, since, entry.EventId)
		if err != nil {
			common.SysError("admin sensitive alert: login history lookup failed: " + err.Error())
			return
		}
		if seen {
			return
		}
	}
	recipients := parseNotificationEmails(common.AdminSensitiveAlertRecipients)
	if len(recipients) == 0 {
		rootEmails, err := model.RootUserEmails()
		if err != nil {
			common.SysError("admin sensitive alert: root email lookup failed: " + err.Error())
			return
		}
		recipients = rootEmails
	}
	if len(recipients) == 0 {
		common.SysError("admin sensitive alert: no recipient configured for audit event " + entry.EventId)
		return
	}
	// One email per event; failures share a key per operator and time window so
	// a retry loop cannot flood the mailbox.
	seed := entry.EventId
	if kind == adminAlertKindDenied {
		seed = fmt.Sprintf("denied:%d:%d", entry.UserId, entry.CreatedAt/adminAlertDeniedWindowSeconds)
	}
	subject, body := BuildAdminAuditAlertEmail(entry, kind)
	for _, recipient := range recipients {
		key := "admin_alert:" + hex.EncodeToString(common.Sha256Raw([]byte(seed+":"+strings.ToLower(recipient))))
		if _, err := QueueSystemEmail(key, AdminSensitiveAlertEmailCategory, 0, entry.UserId, recipient, subject, body, 0); err != nil {
			common.SysError("admin sensitive alert: failed to queue email for audit event " + entry.EventId + ": " + err.Error())
		}
	}
}
