package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// useRegistrationEmailFixture points the handlers at an in-memory database and
// opens sign-up by email code. 88API queues account mail in email_deliveries,
// so the tests read that table instead of capturing an SMTP conversation.
func useRegistrationEmailFixture(t *testing.T) *gorm.DB {
	t.Helper()
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:registration-email-%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.EmailDelivery{}, &model.User{}, &model.UserSession{}))

	previousDB, previousRedis, previousServerAddress := model.DB, common.RedisEnabled, system_setting.ServerAddress
	previousSMTPServer, previousSMTPPort := common.SMTPServer, common.SMTPPort
	common.OptionMapRWMutex.Lock()
	previousRegister, previousPasswordRegister := common.RegisterEnabled, common.PasswordRegisterEnabled
	previousEmailVerification, previousPasswordLogin := common.EmailVerificationEnabled, common.PasswordLoginEnabled
	common.RegisterEnabled, common.PasswordRegisterEnabled = true, true
	common.EmailVerificationEnabled, common.PasswordLoginEnabled = true, true
	common.OptionMapRWMutex.Unlock()
	model.DB, common.RedisEnabled, system_setting.ServerAddress = db, false, "https://gateway.example"
	common.SMTPServer, common.SMTPPort = "127.0.0.1", 1
	t.Cleanup(func() {
		model.DB, common.RedisEnabled, system_setting.ServerAddress = previousDB, previousRedis, previousServerAddress
		common.SMTPServer, common.SMTPPort = previousSMTPServer, previousSMTPPort
		common.OptionMapRWMutex.Lock()
		common.RegisterEnabled, common.PasswordRegisterEnabled = previousRegister, previousPasswordRegister
		common.EmailVerificationEnabled, common.PasswordLoginEnabled = previousEmailVerification, previousPasswordLogin
		common.OptionMapRWMutex.Unlock()
	})
	return db
}

func setRegistrationOption(t *testing.T, option *bool, value bool) {
	t.Helper()
	common.OptionMapRWMutex.Lock()
	previous := *option
	*option = value
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*option = previous
		common.OptionMapRWMutex.Unlock()
	})
}

func requestRegistrationCode(t *testing.T, method string, email string) *httptest.ResponseRecorder {
	t.Helper()
	resp := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(resp)
	if method == http.MethodPost {
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/verification", strings.NewReader(`{"email":"`+email+`"}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
	} else {
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/verification?email="+url.QueryEscape(email), nil)
	}
	SendEmailVerification(ctx)
	return resp
}

func queuedRegistrationMail(t *testing.T, db *gorm.DB) []model.EmailDelivery {
	t.Helper()
	deliveries := []model.EmailDelivery{}
	require.NoError(t, db.Where("category = ?", "email_verification").Order("id").Find(&deliveries).Error)
	return deliveries
}

// A registered address and a new one must be indistinguishable to the caller:
// same status, same body, same cooldown. Only the new address gets a code.
func TestRegistrationCodeDoesNotRevealRegisteredEmail(t *testing.T) {
	db := useRegistrationEmailFixture(t)
	const registered, fresh = "member@example.com", "newcomer@example.com"
	t.Cleanup(func() {
		for _, email := range []string{registered, fresh} {
			common.ReleaseVerificationSend(email, common.EmailVerificationPurpose)
			common.DeleteKey(email, common.EmailVerificationPurpose)
		}
	})
	require.NoError(t, db.Create(&model.User{
		Username: "member",
		Password: "not-a-real-hash",
		Email:    "Member@Example.com",
		AffCode:  "mem1",
		Status:   common.UserStatusEnabled,
	}).Error)

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			for _, email := range []string{registered, fresh} {
				common.ReleaseVerificationSend(email, common.EmailVerificationPurpose)
				common.DeleteKey(email, common.EmailVerificationPurpose)
			}
			require.NoError(t, db.Where("1 = 1").Delete(&model.EmailDelivery{}).Error)

			taken := requestRegistrationCode(t, method, registered)
			assert.Empty(t, queuedRegistrationMail(t, db), "a registered address must not be mailed a sign-up code")
			accepted := requestRegistrationCode(t, method, fresh)

			require.Equal(t, http.StatusOK, accepted.Code)
			assert.Equal(t, accepted.Code, taken.Code)
			assert.JSONEq(t, `{"success":true,"message":""}`, accepted.Body.String())
			assert.Equal(t, accepted.Body.String(), taken.Body.String())
			assert.NotContains(t, taken.Body.String(), "already in use")

			deliveries := queuedRegistrationMail(t, db)
			require.Len(t, deliveries, 1)
			assert.Equal(t, fresh, deliveries[0].Recipient)

			// Asking again inside the cooldown is refused the same way for both.
			takenAgain := requestRegistrationCode(t, method, registered)
			acceptedAgain := requestRegistrationCode(t, method, fresh)
			assert.Equal(t, http.StatusTooManyRequests, acceptedAgain.Code)
			assert.Equal(t, acceptedAgain.Code, takenAgain.Code)
			assert.Equal(t, acceptedAgain.Body.String(), takenAgain.Body.String())
			assert.Len(t, queuedRegistrationMail(t, db), 1)
		})
	}
}

// Sign-up codes are only sent while registration, password registration and
// email verification are all switched on.
func TestRegistrationCodeFollowsRegistrationSettings(t *testing.T) {
	db := useRegistrationEmailFixture(t)
	const email = "applicant@example.com"
	t.Cleanup(func() {
		common.ReleaseVerificationSend(email, common.EmailVerificationPurpose)
		common.DeleteKey(email, common.EmailVerificationPurpose)
	})

	cases := []struct {
		name    string
		option  *bool
		message string
	}{
		{"registration closed", &common.RegisterEnabled, "New user registration has been disabled by administrator"},
		{"password registration closed", &common.PasswordRegisterEnabled, "Password registration has been disabled by administrator, please use third-party account verification"},
		{"email verification off", &common.EmailVerificationEnabled, "Email verification for registration is disabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setRegistrationOption(t, tc.option, false)
			resp := requestRegistrationCode(t, http.MethodGet, email)
			var body struct {
				Success    bool   `json:"success"`
				MessageKey string `json:"message_key"`
			}
			require.NoError(t, common.Unmarshal(resp.Body.Bytes(), &body))
			assert.False(t, body.Success)
			assert.Equal(t, tc.message, body.MessageKey)
			assert.Empty(t, queuedRegistrationMail(t, db))
		})
	}
}

// With password login switched off there is no password to recover: neither a
// reset mail nor a reset is accepted.
func TestPasswordResetFollowsPasswordLoginSetting(t *testing.T) {
	db := useRegistrationEmailFixture(t)
	require.NoError(t, db.Create(&model.User{
		Username: "member",
		Password: "not-a-real-hash",
		Email:    "member@example.com",
		AffCode:  "mem1",
		Status:   common.UserStatusEnabled,
	}).Error)
	setRegistrationOption(t, &common.PasswordLoginEnabled, false)
	const message = "Password login has been disabled by administrator"

	resp := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/reset_password?email=member%40example.com", nil)
	SendPasswordResetEmail(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)
	assert.Contains(t, resp.Body.String(), message)
	var count int64
	require.NoError(t, db.Model(&model.EmailDelivery{}).Count(&count).Error)
	assert.Zero(t, count)

	resp = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(resp)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/reset", strings.NewReader(`{"email":"member@example.com","token":"anything"}`))
	ResetPassword(ctx)
	assert.Contains(t, resp.Body.String(), `"success":false`)
	assert.Contains(t, resp.Body.String(), message)
}
