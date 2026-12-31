package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAutomationStagesRespectLifecycleRules(t *testing.T) {
	now := time.Now().Unix()
	user := &model.MarketingAudienceUser{CreatedAt: now - 90*86400}
	oneShot := model.MarketingAutomationTriggerConfig{MatchDays: 30, MaxSendsPerUser: 1, RepeatIntervalDays: 30}
	stage, ok := automationStage(user, 0, 0, oneShot, now)
	assert.True(t, ok)
	assert.Equal(t, "1", stage)
	_, ok = automationStage(user, 1, now-31*86400, oneShot, now)
	assert.False(t, ok)

	repeating := model.MarketingAutomationTriggerConfig{MatchDays: 30, MaxSendsPerUser: 2, RepeatIntervalDays: 30}
	_, ok = automationStage(user, 1, now-10*86400, repeating, now)
	assert.False(t, ok)
	stage, ok = automationStage(user, 1, now-31*86400, repeating, now)
	assert.True(t, ok)
	assert.Equal(t, "2", stage)
}

func TestAutomationAudienceRulesUseFirstCallAndAffiliateActivitySignals(t *testing.T) {
	now := int64(1_800_000_000)
	registration := automationAudienceRule(model.MarketingSceneRegistration, model.MarketingAutomationTriggerConfig{RegistrationWaitHours: 24}, now)
	assert.Equal(t, now-24*3600, registration.CreatedBefore)
	require.NotNil(t, registration.RequestCountMax)
	assert.Zero(t, *registration.RequestCountMax)

	halfHourRegistration := automationAudienceRule(model.MarketingSceneRegistration, model.MarketingAutomationTriggerConfig{RegistrationWaitHours: 0.5}, now)
	assert.Equal(t, now-30*60, halfHourRegistration.CreatedBefore)

	affiliate := automationAudienceRule(model.MarketingSceneAffiliate, model.MarketingAutomationTriggerConfig{ActiveWithinDays: 30, MinRequestCount: 10, MinTopUpCount: 1}, now)
	assert.True(t, affiliate.RequireAffiliateEnabled)
	assert.Equal(t, now-30*86400, affiliate.LastAPIUseAfter)
	require.NotNil(t, affiliate.RequestCountMin)
	require.NotNil(t, affiliate.TopUpCountMin)
	assert.Equal(t, 10, *affiliate.RequestCountMin)
	assert.Equal(t, 1, *affiliate.TopUpCountMin)
}

func TestAutomationBaselineExcludesOnlyUsersMatchingAtEnableTime(t *testing.T) {
	truncate(t)
	now := time.Now().Unix()
	require.NoError(t, model.EnsureMarketingAutomations())
	require.NoError(t, model.UpdateMarketingAutomation(model.MarketingSceneInactive, true, false, mustMarketingContent(t, model.MarketingSceneInactive), ""))
	automation := &model.MarketingAutomation{}
	require.NoError(t, model.DB.Where("scene = ?", model.MarketingSceneInactive).First(automation).Error)
	assert.False(t, automation.BaselineReady)

	existing := &model.User{Username: "baseline_existing", Password: "password", Email: "baseline-existing@example.com", AffCode: "baseline-aff-existing", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", CreatedAt: now - 90*86400, LastLoginAt: now - 40*86400}
	future := &model.User{Username: "baseline_future", Password: "password", Email: "baseline-future@example.com", AffCode: "baseline-aff-future", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default", CreatedAt: now - 90*86400, LastLoginAt: now}
	require.NoError(t, model.DB.Create(existing).Error)
	require.NoError(t, model.DB.Create(future).Error)
	campaign := &model.MarketingCampaign{Name: "inactive", Scene: model.MarketingSceneInactive, Status: model.MarketingCampaignStatusRunning, AudienceRule: "{}", LocalizedContent: automation.LocalizedContent, ActionPath: "/dashboard/overview", Automatic: true, StartedTime: now}
	require.NoError(t, model.CreateMarketingCampaign(campaign))
	_, triggerConfig, err := model.NormalizeMarketingAutomationTriggerConfig(automation.Scene, automation.TriggerConfig)
	require.NoError(t, err)
	require.NoError(t, captureMarketingAutomationBaseline(automation, campaign, triggerConfig, now))

	require.NoError(t, model.DB.Where("scene = ?", model.MarketingSceneInactive).First(automation).Error)
	assert.True(t, automation.BaselineReady)
	var existingCount, futureCount int64
	require.NoError(t, model.DB.Model(&model.MarketingRecipient{}).Where("user_id = ? AND status = ?", existing.Id, model.MarketingRecipientStatusSkipped).Count(&existingCount).Error)
	require.NoError(t, model.DB.Model(&model.MarketingRecipient{}).Where("user_id = ?", future.Id).Count(&futureCount).Error)
	assert.Equal(t, int64(1), existingCount)
	assert.Zero(t, futureCount)

	require.NoError(t, model.DB.Model(future).Update("last_login_at", now-31*86400).Error)
	require.NoError(t, materializeMarketingAutomations(now))
	var futureRecipient model.MarketingRecipient
	require.NoError(t, model.DB.Where("user_id = ? AND status = ?", future.Id, model.MarketingRecipientStatusPending).First(&futureRecipient).Error)
}

func mustMarketingContent(t *testing.T, scene string) string {
	t.Helper()
	encoded, err := common.Marshal(model.DefaultMarketingContents()[scene])
	require.NoError(t, err)
	return string(encoded)
}

func TestMarketingSendWindowUsesShanghaiTime(t *testing.T) {
	location := time.FixedZone("Asia/Shanghai", 8*60*60)
	assert.False(t, marketingSendWindowOpen(time.Date(2026, 8, 16, 8, 59, 0, 0, location)))
	assert.True(t, marketingSendWindowOpen(time.Date(2026, 8, 16, 9, 0, 0, 0, location)))
	assert.True(t, marketingSendWindowOpen(time.Date(2026, 8, 16, 19, 59, 0, 0, location)))
	assert.False(t, marketingSendWindowOpen(time.Date(2026, 8, 16, 20, 0, 0, 0, location)))
	assert.Equal(t, time.Date(2026, 8, 16, 9, 0, 0, 0, location).Unix(), nextMarketingSendWindow(time.Date(2026, 8, 16, 8, 0, 0, 0, location)).Unix())
	assert.Equal(t, time.Date(2026, 8, 17, 9, 0, 0, 0, location).Unix(), nextMarketingSendWindow(time.Date(2026, 8, 16, 20, 0, 0, 0, location)).Unix())
}

func TestGetLatestMarketingAnnouncementUsesNewestPublishedEntry(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	settings := console_setting.GetConsoleSetting()
	original := settings.Announcements
	t.Cleanup(func() { settings.Announcements = original })
	settings.Announcements = `[
		{"id":1,"content":"Older announcement","publishDate":"2026-08-20T00:00:00Z","type":"default"},
		{"id":3,"content":"Future announcement","publishDate":"2026-08-24T00:00:00Z","type":"warning"},
		{"id":2,"content":"Latest published announcement","extra":"Additional details","publishDate":"2026-08-23T08:00:00Z","type":"success"}
	]`

	announcement := GetLatestMarketingAnnouncement(now.Unix())
	require.NotNil(t, announcement)
	assert.Equal(t, 2, announcement.Id)
	assert.Equal(t, "Latest published announcement", announcement.Content)
	assert.Equal(t, "Additional details", announcement.Extra)
	assert.Equal(t, "2026-08-23T08:00:00Z", announcement.PublishDate)
}

func TestAnnouncementAutomationBackfillsOnlyLatestPublishedEntry(t *testing.T) {
	truncate(t)
	now := common.GetTimestamp()
	settings := console_setting.GetConsoleSetting()
	original := settings.Announcements
	t.Cleanup(func() { settings.Announcements = original })
	settings.Announcements = `[
		{"id":1,"content":"Older announcement","publishDate":"2026-08-20T00:00:00Z","type":"default"},
		{"id":2,"content":"Latest announcement","publishDate":"2026-08-23T00:00:00Z","type":"success"}
	]`
	require.NoError(t, model.EnsureMarketingAutomations())
	require.NoError(t, model.UpdateMarketingAutomation(model.MarketingSceneAnnouncement, true, true, mustMarketingContent(t, model.MarketingSceneAnnouncement), `{"expiry_hours":24}`))
	automation, err := model.GetMarketingAutomation(model.MarketingSceneAnnouncement)
	require.NoError(t, err)
	// Treat both fixture announcements as historical relative to enable time.
	require.NoError(t, model.DB.Model(automation).Update("enabled_time", now).Error)
	automation.EnabledTime = now

	require.NoError(t, materializeAnnouncementCampaigns(automation, now))
	require.NoError(t, materializeAnnouncementCampaigns(automation, now))
	var campaigns []model.MarketingCampaign
	require.NoError(t, model.DB.Where("scene = ?", model.MarketingSceneAnnouncement).Find(&campaigns).Error)
	require.Len(t, campaigns, 1)
	assert.Equal(t, 2, campaigns[0].AnnouncementId)
}

func TestMarketingDeliveryMinuteQuotaIsExactAcrossPolls(t *testing.T) {
	truncate(t)

	const minuteStart = int64(1_800_000_000)
	reserved, err := model.ReserveEmailDeliveryMinuteQuota("marketing-global", minuteStart, 2)
	require.NoError(t, err)
	assert.True(t, reserved)
	reserved, err = model.ReserveEmailDeliveryMinuteQuota("marketing-global", minuteStart, 2)
	require.NoError(t, err)
	assert.True(t, reserved)
	reserved, err = model.ReserveEmailDeliveryMinuteQuota("marketing-global", minuteStart, 2)
	require.NoError(t, err)
	assert.False(t, reserved)
	reserved, err = model.ReserveEmailDeliveryMinuteQuota("marketing-global", minuteStart+60, 2)
	require.NoError(t, err)
	assert.True(t, reserved)
}

func TestMarketingDeliveryRejectsUserDisabledAfterQueueing(t *testing.T) {
	truncate(t)
	user := &model.User{
		Username: "disabled-after-queue", Password: "password",
		Email: "disabled-after-queue@example.com", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, Group: "default",
	}
	require.NoError(t, model.DB.Create(user).Error)
	campaign := &model.MarketingCampaign{
		Name: "status recheck", Scene: model.MarketingSceneCustom,
		Status: model.MarketingCampaignStatusRunning, AudienceRule: `{}`,
		LocalizedContent: `{}`, ActionPath: "/pricing",
	}
	require.NoError(t, model.CreateMarketingCampaign(campaign))
	delivery, _, err := model.EnqueueEmailDelivery(&model.EmailDelivery{
		DeliveryKey: "disabled-after-queue", Category: "marketing_custom",
		RelatedId: campaign.Id, UserId: user.Id, Recipient: user.Email,
		Subject: "subject", Body: "body", Priority: model.EmailPriorityMarketing,
	})
	require.NoError(t, err)
	recipient := &model.MarketingRecipient{
		CampaignId: campaign.Id, UserId: user.Id, DedupeKey: "disabled-after-queue",
		Language: "en", RecipientMasked: "d***@example.com",
		ClickTokenHash: "disabled-after-queue", EmailDeliveryId: delivery.Id,
		Status: model.MarketingRecipientStatusQueued,
	}
	require.NoError(t, model.DB.Create(recipient).Error)
	require.NoError(t, model.DB.Model(user).Update("status", common.UserStatusDisabled).Error)

	allowed, err := marketingEmailDeliveryAllowed(delivery)
	require.NoError(t, err)
	assert.False(t, allowed)
	require.NoError(t, model.DB.First(delivery, delivery.Id).Error)
	require.NoError(t, model.DB.First(recipient, recipient.Id).Error)
	assert.Equal(t, model.EmailDeliveryStatusExpired, delivery.State)
	assert.Equal(t, model.MarketingRecipientStatusSkipped, recipient.Status)
}

func TestCreateMarketingRetryCampaignQueuesOnlySelectedUntrackedDelivery(t *testing.T) {
	truncate(t)
	now := common.GetTimestamp()
	user := &model.User{
		Username: "retry-untracked", Password: "password", Email: "retry-untracked@example.com",
		AffCode: "retry-untracked-aff", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default",
	}
	require.NoError(t, model.DB.Create(user).Error)
	content, err := common.Marshal(map[string]model.MarketingLocalizedContent{
		"zh-CN": {Subject: "Retry subject", Body: "Retry body"},
	})
	require.NoError(t, err)
	sourceCampaign := &model.MarketingCampaign{
		Name: "source", Scene: model.MarketingSceneCustom, Status: model.MarketingCampaignStatusCompleted,
		AudienceRule: "{}", LocalizedContent: string(content), ActionPath: "/wallet", CreatedBy: user.Id,
	}
	require.NoError(t, model.DB.Create(sourceCampaign).Error)
	sourceDelivery := &model.EmailDelivery{
		DeliveryKey: "source-untracked", Category: "marketing_custom", SMTPProfile: "marketing", SMTPChannel: "marketing",
		RelatedId: sourceCampaign.Id, UserId: user.Id, Recipient: user.Email, RecipientMasked: "r***y@example.com",
		Subject: "", Body: "", Priority: model.EmailPriorityMarketing, State: model.EmailDeliveryStatusAcceptedUntracked,
		AcceptedTime: now, DeliveredTime: now, FinalizedTime: now,
	}
	require.NoError(t, model.DB.Create(sourceDelivery).Error)
	sourceRecipient := &model.MarketingRecipient{
		CampaignId: sourceCampaign.Id, UserId: user.Id, DedupeKey: "source-recipient", Language: "zh-CN",
		RecipientMasked: "r***y@example.com", ClickTokenHash: "source-click-token", EmailDeliveryId: sourceDelivery.Id,
		Status: model.MarketingRecipientStatusDelivered, DeliveredTime: now,
	}
	require.NoError(t, model.DB.Create(sourceRecipient).Error)
	result, err := CreateMarketingRetryCampaign(sourceCampaign.Id, []int{sourceDelivery.Id}, "source retry", user.Id)
	require.NoError(t, err)
	assert.Equal(t, 1, result.Requested)
	assert.Equal(t, 1, result.Queued)
	assert.Zero(t, result.Skipped)
	assert.False(t, result.AlreadyExists)

	retryCampaign := &model.MarketingCampaign{}
	require.NoError(t, model.DB.First(retryCampaign, result.CampaignId).Error)
	assert.Equal(t, model.MarketingCampaignStatusRunning, retryCampaign.Status)
	retryRecipient := &model.MarketingRecipient{}
	require.NoError(t, model.DB.Where("campaign_id = ?", result.CampaignId).First(retryRecipient).Error)
	assert.Equal(t, model.MarketingRecipientStatusQueued, retryRecipient.Status)
	retryDelivery := &model.EmailDelivery{}
	require.NoError(t, model.DB.First(retryDelivery, retryRecipient.EmailDeliveryId).Error)
	assert.Equal(t, model.EmailDeliveryStatusQueued, retryDelivery.State)
	assert.Contains(t, retryDelivery.Body, "/api/marketing/c/")
	assert.NotEmpty(t, retryDelivery.Subject)

	repeated, err := CreateMarketingRetryCampaign(sourceCampaign.Id, []int{sourceDelivery.Id}, "source retry", user.Id)
	require.NoError(t, err)
	assert.True(t, repeated.AlreadyExists)
	assert.Equal(t, result.CampaignId, repeated.CampaignId)
	assert.Equal(t, 1, repeated.Queued)
}

func TestFixedMarketingTemplateEscapesCustomContentAndUsesFixedLink(t *testing.T) {
	body := RenderFixedMarketingEmail(`<script>alert("x")</script>`, "<img src=x onerror=alert(1)>\nhello", "https://example.com/wallet", "en")
	assert.NotContains(t, body, "<script>")
	assert.NotContains(t, body, "<img")
	assert.Contains(t, body, "&lt;script&gt;")
	assert.Contains(t, body, "&lt;img src=x onerror=alert(1)&gt;<br>hello")
	assert.Equal(t, 1, strings.Count(body, `href="https://example.com/wallet"`))
}

func TestPreviewMarketingEmailUsesAnnouncementLayoutAndLink(t *testing.T) {
	content, err := common.Marshal(map[string]model.MarketingLocalizedContent{
		"zh-CN": {Subject: "新公告预览", Body: "公告正文"},
	})
	require.NoError(t, err)

	subject, body, err := PreviewMarketingEmail(string(content), "zh-CN", model.MarketingSceneAnnouncement)
	require.NoError(t, err)
	assert.Equal(t, "新公告预览", subject)
	assert.Contains(t, body, "公告正文")
	assert.Contains(t, body, "/dashboard/overview#announcements")
	assert.Contains(t, body, "新公告预览")
}

// The web console saves zhCN / zhTW in the user setting. Those recipients get
// the zh-CN / zh-TW content, the Chinese button and the Chinese site; a stray
// zhTW key next to zh-TW in the campaign content is ignored.
func TestPreviewMarketingEmailAcceptsConsoleLanguageCodes(t *testing.T) {
	setMarketingSites(t, "https://88api.ai", "https://88api.net")
	content, err := common.Marshal(map[string]model.MarketingLocalizedContent{
		"zh-CN": {Subject: "新年快乐", Body: "简体正文"},
		"zh-TW": {Subject: "新年快樂", Body: "繁體正文"},
		"zhTW":  {Subject: "stray", Body: "stray"},
		"en":    {Subject: "Happy New Year", Body: "English body"},
	})
	require.NoError(t, err)

	for _, tc := range []struct{ language, subject, button, link string }{
		{"zhCN", "新年快乐", "前往查看", "https://88api.net/wallet"},
		{"zh_cn", "新年快乐", "前往查看", "https://88api.net/wallet"},
		{"", "新年快乐", "前往查看", "https://88api.net/wallet"},
		{"zhTW", "新年快樂", "前往查看", "https://88api.net/wallet"},
		{"zh_TW", "新年快樂", "前往查看", "https://88api.net/wallet"},
		{"en", "Happy New Year", "View now", "https://88api.ai/wallet"},
		{"ru", "新年快乐", "View now", "https://88api.ai/wallet"},
	} {
		subject, body, err := PreviewMarketingEmail(string(content), tc.language, model.MarketingSceneCustom)
		require.NoError(t, err, tc.language)
		assert.Equal(t, tc.subject, subject, tc.language)
		assert.Contains(t, body, ">"+tc.button+"</a>", tc.language)
		assert.Contains(t, body, `href="`+tc.link+`"`, tc.language)
	}
}

func setMarketingSites(t *testing.T, server, chinese string) {
	t.Helper()
	oldServer, oldChinese := system_setting.ServerAddress, system_setting.MarketingChineseSiteAddress
	t.Cleanup(func() {
		system_setting.ServerAddress, system_setting.MarketingChineseSiteAddress = oldServer, oldChinese
	})
	system_setting.ServerAddress, system_setting.MarketingChineseSiteAddress = server, chinese
}

func TestMarketingSiteURLUsesChineseSiteForChineseRecipients(t *testing.T) {
	setMarketingSites(t, "https://88api.ai/", "https://88api.net")
	for _, language := range []string{"zh-CN", "zh", "zh-TW", ""} {
		assert.Equal(t, "https://88api.net", marketingSiteURL(language), language)
	}
	for _, language := range []string{"en", "ru", "ja"} {
		assert.Equal(t, "https://88api.ai", marketingSiteURL(language), language)
	}
	body := RenderFixedMarketingEmail("s", "b", "https://88api.net/api/marketing/c/x", "zh-CN")
	assert.Contains(t, body, `<a href="https://88api.net" style`)
	assert.NotContains(t, body, "88api.ai")
	body = RenderFixedMarketingEmail("s", "b", "https://88api.ai/api/marketing/c/x", "en")
	assert.NotContains(t, body, "88api.net")

	setMarketingSites(t, "https://88api.ai", "")
	assert.Equal(t, "https://88api.ai", marketingSiteURL("zh-CN"))
}

func TestMarketingClickTargetFollowsRecipientLanguage(t *testing.T) {
	truncate(t)
	setMarketingSites(t, "https://88api.ai", "https://88api.net")
	campaign := &model.MarketingCampaign{
		Name: "click site", Scene: model.MarketingSceneCustom, Status: model.MarketingCampaignStatusRunning,
		AudienceRule: `{}`, LocalizedContent: `{}`, ActionPath: "/wallet",
	}
	require.NoError(t, model.CreateMarketingCampaign(campaign))
	for i, tc := range []struct{ language, want string }{
		{"zh-CN", "https://88api.net/wallet"},
		{"zhCN", "https://88api.net/wallet"},
		{"en", "https://88api.ai/wallet"},
	} {
		token := fmt.Sprintf("click-site-token-%d", i)
		require.NoError(t, model.DB.Create(&model.MarketingRecipient{
			CampaignId: campaign.Id, UserId: 100 + i, DedupeKey: token, Language: tc.language,
			RecipientMasked: "a***@example.com", ClickTokenHash: hashMarketingToken(token),
			Status: model.MarketingRecipientStatusDelivered,
		}).Error)
		target, err := MarketingClickTarget(token)
		require.NoError(t, err)
		assert.Equal(t, tc.want, target, tc.language)
	}
}

func TestValidateMarketingSiteAddress(t *testing.T) {
	for _, ok := range []string{"", "https://88api.net", "https://88api.net/"} {
		assert.NoError(t, ValidateMarketingSiteAddress(ok), ok)
	}
	for _, bad := range []string{"http://88api.net", "88api.net", "https://88api.net/x", "https://88api.net?a=1", "https://u@88api.net"} {
		assert.Error(t, ValidateMarketingSiteAddress(bad), bad)
	}
}

func TestSingleTopUpWinbackLinksToModelCatalog(t *testing.T) {
	assert.Equal(t, "/pricing", marketingActionPath(model.MarketingSceneSingleTopUp))
}
