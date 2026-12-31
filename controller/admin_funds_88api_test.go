package controller

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupAdminFundsTest leaves the operator as a plain administrator, the role
// the funds permissions are meant to restrict.
func setupAdminFundsTest(t *testing.T) (*model.User, service.AuthIdentity, *model.User) {
	t.Helper()
	operator, identity, target := setupAdminUserTest(t)
	require.NoError(t, model.DB.Model(operator).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.PublishUserAuthCache(operator.Id))
	require.NoError(t, model.DB.AutoMigrate(&model.CasbinRule{}, &model.AuthzRole{}))
	require.NoError(t, authz.Init(model.DB))
	previous := common.AdminSensitiveAlertEnabled
	common.AdminSensitiveAlertEnabled = false
	t.Cleanup(func() { common.AdminSensitiveAlertEnabled = previous })
	return operator, identity, target
}

func TestAdminQuotaAdjustNeedsGrantAndBoundProof(t *testing.T) {
	operator, identity, target := setupAdminFundsTest(t)
	adjust := func(value int, proof string, handler gin.HandlerFunc) (int, securityEnrollmentResponse) {
		body := fmt.Sprintf(`{"id":%d,"action":"add_quota","mode":"add","value":%d}`, target.Id, value)
		response := adminUserRequest(http.MethodPost, "/api/user/manage", body, proof, identity, common.RoleAdminUser, nil, handler)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		return response.Code, result
	}
	quotaOf := func() int {
		stored, err := model.GetUserById(target.Id, false)
		require.NoError(t, err)
		return stored.Quota
	}
	operation := func(value int) service.VerificationOperation {
		return service.VerificationOperation{Scope: service.VerificationScopeAdminUserQuotaAdjust,
			Context: []byte(fmt.Sprintf(`{"user_id":%d,"mode":"add","value":%d}`, target.Id, value))}
	}
	before := quotaOf()

	status, result := adjust(500, "", ManageUser)
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, result.Success)
	assert.Equal(t, before, quotaOf())

	require.NoError(t, authz.SetUserPermissions(operator.Id, authz.PermissionsMap{authz.ResourceFunds: {authz.ActionQuotaAdjust: true}}))

	_, result = adjust(500, "", ManageUser)
	assert.Equal(t, "SECURITY_PROOF_REQUIRED", result.Code)
	otherAmount := issueSecurityEnrollmentProof(t, identity, operation(900), service.VerificationMethodPassword)
	_, result = adjust(500, otherAmount, ManageUser)
	assert.Equal(t, "SECURITY_PROOF_CONTEXT_MISMATCH", result.Code)
	assert.Equal(t, before, quotaOf())

	proof := issueSecurityEnrollmentProof(t, identity, operation(500), service.VerificationMethodPassword)
	_, result = adjust(500, proof, ManageUser)
	require.True(t, result.Success, result.Message)
	assert.Equal(t, before+500, quotaOf())
	_, result = adjust(500, proof, ManageUser)
	assert.Equal(t, "SECURITY_PROOF_CONSUMED", result.Code)

	// Access tokens are not asked for a proof, but the owner's grant applies.
	withToken := func(c *gin.Context) {
		c.Set("use_access_token", true)
		ManageUser(c)
	}
	_, result = adjust(100, "", withToken)
	require.True(t, result.Success, result.Message)
	assert.Equal(t, before+600, quotaOf())
	require.NoError(t, authz.SetUserPermissions(operator.Id, authz.PermissionsMap{authz.ResourceFunds: {authz.ActionQuotaAdjust: false}}))
	status, _ = adjust(100, "", withToken)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, before+600, quotaOf())
}

func TestAdminUserUpdateGuardsGroupAndUsername(t *testing.T) {
	operator, identity, target := setupAdminFundsTest(t)
	require.NoError(t, model.DB.Create(&model.User{Username: "taken-name", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", AffCode: "taken-aff"}).Error)
	update := func(username, group string) (int, securityEnrollmentResponse) {
		body := fmt.Sprintf(`{"id":%d,"username":%q,"display_name":"Managed","group":%q}`, target.Id, username, group)
		response := adminUserRequest(http.MethodPut, "/api/user/", body, "", identity, common.RoleAdminUser, nil, UpdateUser)
		var result securityEnrollmentResponse
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		return response.Code, result
	}
	stored := func() *model.User {
		user, err := model.GetUserById(target.Id, false)
		require.NoError(t, err)
		return user
	}

	status, result := update("managed-user", "vip")
	assert.Equal(t, http.StatusForbidden, status)
	assert.False(t, result.Success)
	assert.Equal(t, "default", stored().Group)

	_, result = update("managed-user", "default")
	require.True(t, result.Success, result.Message)
	assert.Equal(t, "Managed", stored().DisplayName)

	_, result = update("taken-name", "default")
	assert.False(t, result.Success)
	assert.Equal(t, "Username already exists or has been deleted", result.MessageKey)
	assert.Equal(t, "managed-user", stored().Username)

	require.NoError(t, authz.SetUserPermissions(operator.Id, authz.PermissionsMap{authz.ResourceFunds: {authz.ActionUserGroup: true}}))
	_, result = update("managed-user", "vip")
	require.True(t, result.Success, result.Message)
	assert.Equal(t, "vip", stored().Group)
	var audit model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "user.update").Last(&audit).Error)
	auditJSON, err := common.Marshal(audit.Other.Op.Params)
	require.NoError(t, err)
	assert.Contains(t, string(auditJSON), `"group_from":"default"`)
	assert.Contains(t, string(auditJSON), `"group_to":"vip"`)
}

func TestAdminAuditAlertClassificationAndEmail(t *testing.T) {
	entry := func(role int, category, action string, success bool, params model.AuditFields) model.AuditLog {
		return model.AuditLog{EventId: "evt-1", UserId: 7, Username: "ops-admin", ActorRole: role, Category: category, Action: action,
			Success: success, Status: http.StatusOK, Method: http.MethodPost, Route: "/api/user/manage", Ip: "203.0.113.9", CreatedAt: 1796500000,
			Other: model.AuditOther{Op: &model.AuditOperation{Action: action, Params: params}}}
	}
	for _, test := range []struct {
		name  string
		entry model.AuditLog
		want  string
	}{
		{"root is never reported", entry(common.RoleRootUser, model.AuditCategoryOperation, "user.quota_add", true, nil), ""},
		{"balance change", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.quota_add", true, nil), "operation"},
		{"unclassified action is reported", entry(common.RoleAdminUser, model.AuditCategoryOperation, "future.action", true, nil), "operation"},
		{"refused attempt", entry(common.RoleAdminUser, model.AuditCategoryOperation, "redemption.update", false, nil), "denied"},
		{"routine channel toggle", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.status_update", true, nil), ""},
		{"failed routine action", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.status_update", false, nil), ""},
		{"channel routing edit", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changes": []service.ChannelChange{{Field: "models", Added: []string{"a"}}, {Field: "group"}, {Field: "priority", From: 5, To: 6}, {Field: "weight", From: 0, To: 5}}}), ""},
		{"channel saved without an edit", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changes": []service.ChannelChange{}}), ""},
		{"channel models edited together with an override", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changes": []service.ChannelChange{{Field: "models", Added: []string{"a"}}, {Field: "param_override"}}}), "operation"},
		{"channel edit without recorded changes", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changed_fields": []string{"models"}}), "operation"},
		{"channel priority drag", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.priority_reorder", true, nil), ""},
		{"plain user save", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"id": 7, "username": "u"}), ""},
		{"user save behind a proof that changed nothing", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"password_reset": false, "admin_permissions_updated": false}), ""},
		{"user group change", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"group_from": "default", "group_to": "vip"}), "operation"},
		{"user password reset", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"password_reset": true, "admin_permissions_updated": false}), "operation"},
		{"admin permissions rewritten", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"password_reset": false, "admin_permissions_updated": true}), "operation"},
		{"user inviter change", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", true, model.AuditFields{"previous_inviter_id": 1, "inviter_id": 2}), "operation"},
		{"refused user edit", entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.update", false, nil), "denied"},
		{"access token created", entry(common.RoleAdminUser, model.AuditCategorySecurity, "access_token.generate", true, nil), "operation"},
		{"own api key created", entry(common.RoleAdminUser, model.AuditCategorySecurity, "token.create", true, nil), ""},
		{"sign-in", entry(common.RoleAdminUser, model.AuditCategoryLogin, "login", true, nil), "login"},
		{"access token request log", entry(common.RoleAdminUser, model.AuditCategoryAccessToken, "", true, nil), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, service.AdminAuditAlertKind(test.entry))
		})
	}

	quotaPerUnit := func(amount float64) int { return int(amount * common.QuotaPerUnit) }
	general := operation_setting.GetGeneralSetting()
	previousDisplay := general.QuotaDisplayType
	general.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	t.Cleanup(func() { general.QuotaDisplayType = previousDisplay })
	for _, test := range []struct {
		name, action string
		kind         string
		params       model.AuditFields
		subject      string
		body         []string
	}{
		{"balance", "user.quota_add", "operation", model.AuditFields{"target_user_id": 3946, "target_username": "buyer@example.com", "mode": "add",
			"requested_quota": quotaPerUnit(5000), "from": quotaPerUnit(9436.05), "to": quotaPerUnit(14436.05), "verification_method": "2fa"},
			"ops-admin 给 buyer@example.com 加余额 ＄5,000（＄9,436.05 → ＄14,436.05）", []string{"原来", "现在", "buyer@example.com (3946)", "已用动态口令二次验证"}},
		{"refused balance", "user.quota_add", "denied", model.AuditFields{"target_user_id": 3946, "requested_quota": quotaPerUnit(5000), "failure_reason": "permission_denied"},
			"ops-admin 操作没有成功：给 用户 3946 加余额 ＄5,000（没有权限）", []string{"10 分钟内的其他失败不再单独通知"}},
		{"group", "user.update", "operation", model.AuditFields{"id": 35834, "username": "tri", "target_user_id": 35834, "group_from": "default", "group_to": "300RPM"},
			"ops-admin 把用户 tri (35834) 分组 default → 300RPM", nil},
		{"inviter and password", "user.update", "operation", model.AuditFields{"id": 7, "username": "mg", "previous_inviter_id": 16662, "inviter_id": 0, "password_reset": true},
			"ops-admin 修改用户 mg (7)：邀请人 用户 16662 → 无，密码已重置", nil},
		{"disable", "user.manage", "operation", model.AuditFields{"id": 7, "username": "mg", "action": "disable"}, "ops-admin 停用用户 mg (7)", nil},
		{"channel values", "channel.update", "operation", model.AuditFields{"id": 342, "name": "Gemini", "changes": []service.ChannelChange{
			{Field: "priority", From: int64(5), To: int64(6)}, {Field: "auto_ban", From: true, To: false}}},
			"ops-admin 把渠道「Gemini」(342) 优先级 5 → 6，自动禁用 开 → 关", nil},
		{"channel secret and list", "channel.update", "operation", model.AuditFields{"id": 342, "name": "Gemini", "changes": []service.ChannelChange{
			{Field: "key"}, {Field: "models", Added: []string{"a", "b"}, Removed: []string{"c"}}, {Field: "setting.proxy"}, {Field: "remark", From: "", To: "x"}}},
			"ops-admin 修改渠道「Gemini」(342)：密钥已更换，模型增加 a、b；去掉 c，代理已修改 等 4 项", []string{"（空）"}},
		{"key view", "channel.key_view", "operation", model.AuditFields{"id": 342, "name": "Gemini"}, "ops-admin 查看渠道密钥：渠道「Gemini」(342)", nil},
		{"delete channel", "channel.delete", "operation", model.AuditFields{"id": 342, "name": "Gemini"}, "ops-admin 删除渠道「Gemini」(342)", nil},
		{"commission transfer", "affiliate.transfer.review", "operation", model.AuditFields{"transfer_id": 9, "user_id": 14656, "amount_cents": int64(123456), "approved": true, "risk_score": 5},
			"ops-admin 通过用户 14656 的佣金转余额 ¥1,234.56", []string{"自邀评分"}},
		{"refused route", "generic", "denied", model.AuditFields{"method": "PUT", "route": "/api/channel/"}, "ops-admin 操作没有成功：修改渠道（没有权限或没有通过二次验证）", nil},
		{"unknown action", "future.action", "operation", nil, "ops-admin 执行了还没有中文说明的操作 future.action（PUT /api/channel/）", nil},
		{"new sign-in address", "login", "login", nil, "ops-admin 从新 IP 203.0.113.9 登录后台", []string{"近 30 天没有从这个 IP 登录过"}},
	} {
		t.Run("wording/"+test.name, func(t *testing.T) {
			audit := entry(common.RoleAdminUser, model.AuditCategoryOperation, test.action, test.kind != "denied", test.params)
			audit.Method, audit.Route, audit.Status = http.MethodPut, "/api/channel/", http.StatusForbidden
			subject, body := service.BuildAdminAuditAlertEmail(audit, test.kind)
			assert.Equal(t, test.subject, subject)
			for _, part := range append(test.body, "203.0.113.9", "evt-1") {
				assert.Contains(t, body, part)
			}
		})
	}

	subject, body := service.BuildAdminAuditAlertEmail(entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.create", true, model.AuditFields{
		"target_user_id": 5211, "username": "<b>铁头</b>\r\nBcc: x@example.com", "unlisted_secret": "sk-should-not-appear",
	}), "operation")
	assert.NotContains(t, subject, "\n")
	assert.Contains(t, body, "&lt;b&gt;铁头&lt;/b&gt;")
	assert.NotContains(t, body, "<b>铁头")
	assert.NotContains(t, body, "sk-should-not-appear")
}

// An edit is recorded with every changed field, old and new, while anything
// that can hold a credential is recorded by name only.
func TestChannelUpdateAuditRecordsEveryChange(t *testing.T) {
	setupTaskPluginBindChannelTest(t)
	var last model.AuditLog
	previousObserver := model.AuditLogObserver
	model.AuditLogObserver = func(entry model.AuditLog) { last = entry }
	t.Cleanup(func() { model.AuditLogObserver = previousObserver })
	channel := model.Channel{Type: 1, Key: "sk-old-secret", Status: common.ChannelStatusEnabled, Name: "origin", Models: "a,b", Group: "default",
		BaseURL: common.GetPointer("https://user:url-secret@old.example.com/v1?token=query-secret"), Priority: common.GetPointer(int64(5)), Weight: common.GetPointer(uint(0)), AutoBan: common.GetPointer(1),
		ModelMapping: common.GetPointer(`{"a":"x"}`), Setting: common.GetPointer(`{"proxy":""}`), ParamOverride: common.GetPointer(`{"temperature": 1}`)}
	require.NoError(t, model.DB.Create(&channel).Error)
	update := func(fields string) (string, []service.ChannelChange) {
		t.Helper()
		last = model.AuditLog{}
		response := adminUserRequest(http.MethodPut, "/api/channel/", fmt.Sprintf(`{"id":%d,%s}`, channel.Id, fields), "", service.AuthIdentity{UserID: 1}, common.RoleRootUser, nil, UpdateChannel)
		require.Contains(t, response.Body.String(), `"success":true`)
		require.Equal(t, "channel.update", last.Action)
		changes, ok := last.Other.Op.Params["changes"].([]service.ChannelChange)
		require.True(t, ok)
		var stored model.AuditLog
		require.NoError(t, model.LOG_DB.Last(&stored).Error)
		encoded, err := common.Marshal(stored.Other)
		require.NoError(t, err)
		return string(encoded), changes
	}

	stored, changes := update(`"priority":6`)
	assert.Equal(t, []service.ChannelChange{{Field: "priority", From: int64(5), To: int64(6)}}, changes)
	assert.Contains(t, stored, `"changes":[{"field":"priority","from":5,"to":6}]`)

	_, changes = update(`"weight":3,"auto_ban":0,"name":"renamed"`)
	assert.Equal(t, []service.ChannelChange{{Field: "name", From: "origin", To: "renamed"}, {Field: "weight", From: 0, To: 3}, {Field: "auto_ban", From: true, To: false}}, changes)

	stored, changes = update(`"models":"b,c","model_mapping":"{\"a\":\"y\"}","key":"sk-new-secret","base_url":"https://new.example.com/v1","param_override":"{\"temperature\":0,\"metadata\":\"override-secret\"}","setting":"{\"proxy\":\"socks5://u:proxy-secret@h:1\",\"force_format\":true}"`)
	assert.Equal(t, []service.ChannelChange{
		{Field: "base_url", From: "https://old.example.com/v1", To: "https://new.example.com/v1"},
		{Field: "key"},
		{Field: "models", Added: []string{"c"}, Removed: []string{"a"}},
		{Field: "model_mapping", Added: []string{"a → y"}, Removed: []string{"a → x"}},
		{Field: "param_override"},
		{Field: "setting.force_format", From: false, To: true},
		{Field: "setting.proxy"},
	}, changes)
	assert.NotContains(t, stored, "secret")
	_, body := service.BuildAdminAuditAlertEmail(last, "operation")
	assert.NotContains(t, body, "secret")

	// Saving the form again, re-indented and with explicit defaults, is no edit.
	_, changes = update(`"priority":6,"models":"b,c","model_mapping":"{ \"a\": \"y\" }","param_override":"{\n  \"metadata\": \"override-secret\",\n  \"temperature\": 0\n}","setting":"{\"proxy\":\"socks5://u:proxy-secret@h:1\",\"force_format\":true,\"pass_through_body_enabled\":false}","settings":"{\"claude_thinking_compat_mode\":\"auto\",\"balance_query\":{\"mode\":\"disabled\",\"response\":{},\"refresh_minutes\":15,\"low_balance_threshold\":\"10\"}}"`)
	assert.Empty(t, changes)

	_, changes = update(`"settings":"{\"claude_thinking_compat_mode\":\"off\",\"balance_query\":{\"mode\":\"auto\",\"refresh_minutes\":15}}"`)
	assert.Equal(t, []service.ChannelChange{{Field: "settings.balance_query"}, {Field: "settings.claude_thinking_compat_mode"}}, changes)

	// Every editable column must be compared: a new Channel field has to be
	// added to DiffChannel or to this list of values an edit does not own.
	notEdited := []string{"id", "status", "created_time", "test_time", "response_time", "balance", "balance_updated_time", "balance_info", "used_quota", "channel_info", "settings", "setting"}
	before, after := model.Channel{}, model.Channel{}
	value := reflect.ValueOf(&after).Elem()
	for i := range value.NumField() {
		name, _, _ := strings.Cut(value.Type().Field(i).Tag.Get("json"), ",")
		if name == "-" || slices.Contains(notEdited, name) {
			continue
		}
		field := value.Field(i)
		if field.Kind() == reflect.Pointer {
			field.Set(reflect.New(field.Type().Elem()))
			field = field.Elem()
		}
		switch {
		case field.Kind() == reflect.String:
			field.SetString(`{"changed":"1"}`)
		case field.CanInt():
			field.SetInt(1)
		case field.CanUint():
			field.SetUint(1)
		}
		assert.Contains(t, service.ChannelChangeFields(service.DiffChannel(&before, &after)), name)
	}
}
