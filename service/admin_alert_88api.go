package service

import (
	"encoding/hex"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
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
	"channel.used_quota_reset", "channel.upstream_apply", "channel.upstream_apply_all", "channel.upstream_detect_all",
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
// changes while tuning routing.
var adminRoutineChannelFields = []string{"models", "group"}

var adminAlertActionLabels = map[string]string{
	"user.quota_add":               "增加用户余额",
	"user.quota_subtract":          "减少用户余额",
	"user.quota_override":          "覆盖用户余额",
	"user.topup_complete":          "手动补单",
	"user.create":                  "新建用户",
	"user.update":                  "编辑用户",
	"user.delete":                  "删除用户",
	"user.manage":                  "管理用户状态或角色",
	"user.reset_passkey":           "重置用户通行密钥",
	"user.2fa_disable":             "关闭用户两步验证",
	"user.binding_clear":           "清除用户第三方绑定",
	"user.oauth_unbind":            "解除用户 OAuth 绑定",
	"redemption.create":            "生成兑换码",
	"redemption.update":            "编辑兑换码",
	"redemption.delete":            "删除兑换码",
	"redemption.delete_batch":      "批量删除兑换码",
	"redemption.delete_invalid":    "清理失效兑换码",
	"subscription.plan_create":     "新建订阅套餐",
	"subscription.plan_update":     "编辑订阅套餐",
	"subscription.bind":            "给用户绑定订阅",
	"subscription.plan_reset":      "重置套餐下的订阅",
	"subscription.user_plan_reset": "重置用户订阅",
	"channel.create":               "新建渠道",
	"channel.update":               "编辑渠道",
	"channel.delete":               "删除渠道",
	"channel.delete_batch":         "批量删除渠道",
	"channel.delete_disabled":      "删除全部已禁用渠道",
	"channel.copy":                 "复制渠道",
	"channel.key_view":             "查看渠道密钥",
	"channel.balance_token_view":   "查看渠道余额查询凭据",
	"channel.multi_key_manage":     "管理渠道多密钥",
	"invoice.request.purge":        "彻底清除发票申请",
	"access_token.generate":        "生成访问令牌",
	"access_token.update":          "修改访问令牌权限",
	"login":                        "管理员从新 IP 登录",
}

// adminAlertParamLabels is an allowlist: only these audit parameters reach the
// email, so a parameter added to an audit record later is never mailed blindly.
var adminAlertParamLabels = []struct{ key, label string }{
	{"target_user_id", "目标用户 ID"},
	{"target_username", "目标用户名"},
	{"username", "用户名"},
	{"id", "对象 ID"},
	{"name", "名称"},
	{"action", "动作"},
	{"mode", "方式"},
	{"quota", "变动额度"},
	{"from", "变动前余额"},
	{"to", "变动后余额"},
	{"group_from", "原分组"},
	{"group_to", "新分组"},
	{"password_reset", "重置了密码"},
	{"admin_permissions_updated", "修改了管理员权限"},
	{"role", "角色"},
	{"trade_no", "订单号"},
	{"money", "订单金额"},
	{"count", "数量"},
	{"changed_fields", "改动字段"},
	{"plan_id", "套餐 ID"},
	{"bindingType", "绑定类型"},
	{"verification_method", "二次验证方式"},
	{"failure_reason", "失败原因"},
	{"method", "请求方法"},
	{"route", "接口"},
}

var adminAlertQuotaParams = []string{"quota", "from", "to"}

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

func channelUpdateIsRoutine(entry model.AuditLog) bool {
	if entry.Other.Op == nil {
		return false
	}
	fields, ok := entry.Other.Op.Params["changed_fields"].([]string)
	if !ok || len(fields) == 0 {
		return false
	}
	return !slices.ContainsFunc(fields, func(field string) bool {
		return !slices.Contains(adminRoutineChannelFields, field)
	})
}

// BuildAdminAuditAlertEmail renders the subject and HTML body for one entry.
func BuildAdminAuditAlertEmail(entry model.AuditLog, kind string) (subject string, body string) {
	label := adminAlertActionLabels[entry.Action]
	if label == "" {
		label = entry.Content
	}
	if label == "" {
		label = entry.Action
	}
	result := "成功"
	switch {
	case kind == adminAlertKindDenied:
		result = fmt.Sprintf("失败或被拒绝（HTTP %d）；同一操作人 %d 分钟内的其他失败不再单独通知，详见审计日志", entry.Status, adminAlertDeniedWindowSeconds/60)
	case kind == adminAlertKindLogin:
		result = fmt.Sprintf("登录成功；该账号近 %d 天没有从这个 IP 登录过", adminAlertLoginLookbackDays)
	}
	authMethod := "浏览器登录"
	if entry.AuthMethod == "access_token" {
		authMethod = "访问令牌"
	}
	rows := [][2]string{
		{"操作", label},
		{"结果", result},
		{"操作人", fmt.Sprintf("%s（ID %d，管理员）", entry.Username, entry.UserId)},
		{"时间", time.Unix(entry.CreatedAt, 0).In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05") + "（北京时间）"},
		{"来源 IP", entry.Ip},
		{"登录方式", authMethod},
	}
	if entry.Other.Op != nil {
		for _, param := range adminAlertParamLabels {
			value, ok := entry.Other.Op.Params[param.key]
			if !ok || value == nil || fmt.Sprint(value) == "" {
				continue
			}
			text := fmt.Sprint(value)
			if quota, isInt := value.(int); isInt && slices.Contains(adminAlertQuotaParams, param.key) {
				text = logger.FormatQuota(quota)
			}
			rows = append(rows, [2]string{param.label, text})
		}
	}
	rows = append(rows,
		[2]string{"接口", entry.Method + " " + entry.Route},
		[2]string{"审计记录", entry.EventId},
	)
	var builder strings.Builder
	builder.WriteString("<p>管理员执行了敏感操作，详情如下。完整记录见后台「审计日志」。</p><table cellpadding=\"6\" style=\"border-collapse:collapse\">")
	for _, row := range rows {
		builder.WriteString("<tr><td style=\"border:1px solid #ddd;white-space:nowrap\">")
		builder.WriteString(html.EscapeString(row[0]))
		builder.WriteString("</td><td style=\"border:1px solid #ddd\">")
		builder.WriteString(html.EscapeString(row[1]))
		builder.WriteString("</td></tr>")
	}
	builder.WriteString("</table><p>如果这不是你安排的操作，请立即停用该管理员账号并检查其访问令牌。</p>")
	subject = fmt.Sprintf("【%s 管理员操作】%s：%s", common.SystemName, entry.Username, label)
	if kind == adminAlertKindDenied {
		subject += "（失败）"
	}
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
