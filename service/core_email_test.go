package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	appI18n "github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCoreEmailTemplatesRenderForEverySupportedLanguage(t *testing.T) {
	keys := []string{
		constant.EmailTemplateKeyAccountVerificationUser,
		constant.EmailTemplateKeyPasswordResetUser,
		constant.EmailTemplateKeyQuotaWarningUser,
		constant.EmailTemplateKeyChannelStatusAdmin,
		constant.EmailTemplateKeyInspectionAlertAdmin,
	}
	for _, lang := range appI18n.SupportedLanguages() {
		for _, key := range keys {
			t.Run(lang+"/"+key, func(t *testing.T) {
				subject, body, err := PreviewEmailTemplateForLang(key, lang, "", "")
				require.NoError(t, err)
				require.NotEmpty(t, subject)
				require.NotEmpty(t, body)
				assert.NotContains(t, subject, "{{")
				assert.NotContains(t, body, "{{")
				assert.NotContains(t, subject, "core_email.")
				assert.NotContains(t, body, "core_email.")
			})
		}
	}
}

func TestCoreEmailTemplatePreviewsAreLocalizedAndComplete(t *testing.T) {
	tests := []struct {
		name            string
		key             string
		lang            string
		subjectContains string
		bodyContains    []string
	}{
		{
			name:            "verification-zh",
			key:             constant.EmailTemplateKeyAccountVerificationUser,
			lang:            "zh-CN",
			subjectContains: "邮箱验证码",
			bodyContains:    []string{"验证你的邮箱", "428615", "分钟后失效"},
		},
		{
			name:            "password-reset-en",
			key:             constant.EmailTemplateKeyPasswordResetUser,
			lang:            "en",
			subjectContains: "Reset your",
			bodyContains:    []string{"Reset your password", "Reset password", "user%40example.com"},
		},
		{
			name:            "quota-warning-zh",
			key:             constant.EmailTemplateKeyQuotaWarningUser,
			lang:            "zh-CN",
			subjectContains: "额度预警",
			bodyContains:    []string{"低于预警阈值", "$5.00", "自动发送"},
		},
		{
			name:            "channel-status-en",
			key:             constant.EmailTemplateKeyChannelStatusAdmin,
			lang:            "en",
			subjectContains: "Channel status changed",
			bodyContains:    []string{"status change", "Example Channel", "sent automatically"},
		},
		{
			name:            "inspection-alert-zh",
			key:             constant.EmailTemplateKeyInspectionAlertAdmin,
			lang:            "zh-CN",
			subjectContains: "巡检告警",
			bodyContains:    []string{"巡检已完成", "1 个渠道", "自动发送"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			subject, body, err := PreviewEmailTemplateForLang(test.key, test.lang, "", "")
			require.NoError(t, err)
			assert.Contains(t, subject, test.subjectContains)
			assert.NotContains(t, subject, "{{")
			assert.NotContains(t, body, "{{")
			for _, expected := range test.bodyContains {
				assert.Contains(t, body, expected)
			}
		})
	}
}

func TestQuotaWarningEmailUsesConfiguredDisplayCurrency(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	originalType := settings.QuotaDisplayType
	originalSymbol := settings.CustomCurrencySymbol
	originalRate := settings.CustomCurrencyExchangeRate
	originalUSDExchangeRate := operation_setting.USDExchangeRate
	t.Cleanup(func() {
		settings.QuotaDisplayType = originalType
		settings.CustomCurrencySymbol = originalSymbol
		settings.CustomCurrencyExchangeRate = originalRate
		operation_setting.USDExchangeRate = originalUSDExchangeRate
	})

	spec, ok := constant.FindEmailTemplateSpec(constant.EmailTemplateKeyQuotaWarningUser)
	require.True(t, ok)
	sampleQuota := int(5 * common.QuotaPerUnit)

	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	_, usdBody, err := PreviewEmailTemplateForLang(
		constant.EmailTemplateKeyQuotaWarningUser,
		"en",
		spec.DefaultSubject,
		spec.DefaultBody,
	)
	require.NoError(t, err)
	assert.Contains(t, usdBody, "$5.00")

	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	operation_setting.USDExchangeRate = 7.2
	_, cnyBody, err := PreviewEmailTemplateForLang(
		constant.EmailTemplateKeyQuotaWarningUser,
		"zh-CN",
		spec.DefaultSubject,
		spec.DefaultBody,
	)
	require.NoError(t, err)
	assert.Contains(t, cnyBody, "¥36.00")

	settings.QuotaDisplayType = operation_setting.QuotaDisplayTypeCustom
	settings.CustomCurrencySymbol = "¤"
	settings.CustomCurrencyExchangeRate = 2.5
	notification := buildQuotaWarningNotification(
		dto.UserSetting{Language: "en", NotifyType: dto.NotifyTypeEmail},
		sampleQuota,
		"https://example.com/wallet",
	)
	assert.Contains(t, notification.Content, "¤12.50")
	assert.Contains(t, notification.Content, "Top up now")
	assert.Contains(t, notification.Content, `href="https://example.com/wallet"`)
}

func TestBuildAccountVerificationEmailUsesLocalizedBrandLayout(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://88api.ai/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	subject, body := BuildAccountVerificationEmail("zh-CN", "935107", "")
	assert.Contains(t, subject, "邮箱验证码")
	assert.Contains(t, body, "935107")
	assert.Contains(t, body, "验证你的邮箱")
	assert.Contains(t, body, "border-radius:14px")
	assert.Contains(t, body, `href="https://88api.ai"`)
	assert.NotContains(t, body, "{{")
}

func TestBuildPasswordResetEmailEscapesQueryValues(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	subject, body := BuildPasswordResetEmail("en", "alice+ops@example.com", "token/with space", "")
	assert.Contains(t, subject, "Reset your")
	assert.Contains(t, body, "alice%2Bops%40example.com")
	assert.Contains(t, body, "token%2Fwith+space")
	assert.Contains(t, body, "Reset password")
	assert.NotContains(t, body, "{{")
}

func TestCustomerEmailsUseRequestSite(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://88api.ai"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	_, reset := BuildPasswordResetEmail("en", "a@example.com", "tok", "https://88api.net/")
	assert.Contains(t, reset, "https://88api.net/user/reset?email=a%40example.com&amp;token=tok")
	assert.NotContains(t, reset, "88api.ai/user/reset")

	_, verify := BuildAccountVerificationEmail("en", "123456", "https://88api.net")
	assert.Contains(t, verify, `href="https://88api.net"`)
}

func TestSystemEmailsUseChineseSiteForChineseRecipients(t *testing.T) {
	oldServer, oldChinese := system_setting.ServerAddress, system_setting.SystemEmailChineseSiteAddress
	t.Cleanup(func() {
		system_setting.ServerAddress, system_setting.SystemEmailChineseSiteAddress = oldServer, oldChinese
	})
	system_setting.ServerAddress, system_setting.SystemEmailChineseSiteAddress = "https://88api.ai", "https://88api.net"

	alert := func(lang string) string {
		data := dto.NewNotify(dto.NotifyTypeQuotaExceed, "Quota warning", "{{value}}\nhttps://88api.ai.example.com",
			[]any{dto.NotifyLink{URL: "https://88api.ai/wallet", Label: "Top up"}})
		_, body := BuildSystemAlertEmail(lang, data)
		return body
	}
	for _, lang := range []string{"zh-CN", "zh-TW", "", "zhCN", "zhTW"} {
		body := alert(lang)
		assert.Contains(t, body, `href="https://88api.net/wallet"`, lang)
		assert.NotContains(t, body, "https://88api.ai/", lang)
		assert.Contains(t, body, "https://88api.ai.example.com", lang)
	}
	assert.Contains(t, alert("en"), `href="https://88api.ai/wallet"`)

	// A reset link keeps the site the customer requested from.
	_, reset := BuildPasswordResetEmail("zh-CN", "a@example.com", "tok", "https://88api.ai")
	assert.Contains(t, reset, "https://88api.ai/user/reset")

	system_setting.SystemEmailChineseSiteAddress = ""
	assert.Contains(t, alert("zh-CN"), `href="https://88api.ai/wallet"`)
}

func TestBuildSystemAlertEmailWrapsDynamicNotificationContent(t *testing.T) {
	data := dto.NewNotify(
		dto.NotifyTypeQuotaExceed,
		"Quota warning",
		"Remaining quota: {{value}}\nTop up now",
		[]interface{}{"$5"},
	)
	subject, body := BuildSystemAlertEmail("en", data)
	require.Equal(t, "Quota warning", subject)
	assert.Contains(t, body, "Remaining quota: $5<br/>Top up now")
	assert.Contains(t, body, "sent automatically")
	assert.False(t, strings.Contains(body, "{{value}}"))
}

func TestBuildSystemAlertEmailEscapesUntrustedProviderContent(t *testing.T) {
	data := dto.NewNotify(
		dto.NotifyTypeChannelUpdate,
		"Channel disabled",
		`provider error: <a href="https://attacker.example">re-authenticate</a><script>alert(1)</script>`,
		nil,
	)
	_, body := BuildSystemAlertEmail("en", data)
	assert.Contains(t, body, `&lt;a href=&#34;https://attacker.example&#34;&gt;`)
	assert.Contains(t, body, `&lt;script&gt;alert(1)&lt;/script&gt;`)
	assert.NotContains(t, body, `<script>alert(1)</script>`)
}

func TestBuildSystemAlertEmailRendersOnlyHTTPNotifyLinksAsButtons(t *testing.T) {
	data := dto.NewNotify(
		dto.NotifyTypeInspectionAlert,
		"Channel balance",
		"Channel <b>{{value}}</b>\n{{value}}\nOther: {{value}}",
		[]any{
			"<i>name</i>",
			dto.NotifyLink{URL: `https://up.example.com/?a=1&b="x"`, Label: "<Open> upstream"},
			dto.NotifyLink{URL: "javascript:alert(1)", Label: "bad"},
		},
	)
	_, body := BuildSystemAlertEmail("en", data)
	assert.Contains(t, body, "Channel &lt;b&gt;&lt;i&gt;name&lt;/i&gt;&lt;/b&gt;")
	assert.Contains(t, body, `<br/><a href="https://up.example.com/?a=1&amp;b=&#34;x&#34;" style="display:inline-block;`)
	assert.Contains(t, body, `">&lt;Open&gt; upstream</a>`)
	assert.NotContains(t, body, `>https://up.example.com`)
	assert.Contains(t, body, "Other: javascript:alert(1)")
	assert.NotContains(t, body, `href="javascript:`)
	assert.Equal(t, "https://up.example.com", fmt.Sprintf("%v", dto.NotifyLink{URL: "https://up.example.com", Label: "Open"}))
}

func TestNotificationEmailTemplateKeyRoutesBusinessNotifications(t *testing.T) {
	tests := map[string]string{
		dto.NotifyTypeQuotaExceed:          constant.EmailTemplateKeyQuotaWarningUser,
		dto.NotifyTypeChannelUpdate:        constant.EmailTemplateKeyChannelStatusAdmin,
		"channel_update_12_3":              constant.EmailTemplateKeyChannelStatusAdmin,
		dto.NotifyTypeChannelTest:          constant.EmailTemplateKeyInspectionAlertAdmin,
		dto.NotifyTypeInspectionAlert:      constant.EmailTemplateKeyInspectionAlertAdmin,
		"future_unclassified_notification": constant.EmailTemplateKeySystemAlertUser,
	}
	for notificationType, expected := range tests {
		t.Run(notificationType, func(t *testing.T) {
			assert.Equal(t, expected, NotificationEmailTemplateKey(notificationType))
		})
	}
}
