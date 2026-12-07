package controller

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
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
		{"channel routing edit", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changed_fields": []string{"models", "group"}}), ""},
		{"channel key edit", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changed_fields": []string{"models", "key"}}), "operation"},
		{"channel edit without tracked fields", entry(common.RoleAdminUser, model.AuditCategoryOperation, "channel.update", true, model.AuditFields{"changed_fields": []string{}}), "operation"},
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

	audit := entry(common.RoleAdminUser, model.AuditCategoryOperation, "user.quota_add", true, model.AuditFields{
		"target_user_id": 5211, "target_username": "<b>铁头</b>", "mode": "add", "unlisted_secret": "sk-should-not-appear",
	})
	subject, body := service.BuildAdminAuditAlertEmail(audit, "operation")
	assert.Contains(t, subject, "ops-admin")
	assert.Contains(t, subject, "增加用户余额")
	assert.Contains(t, body, "5211")
	assert.Contains(t, body, "203.0.113.9")
	assert.Contains(t, body, "&lt;b&gt;铁头&lt;/b&gt;")
	assert.NotContains(t, body, "sk-should-not-appear")
}
