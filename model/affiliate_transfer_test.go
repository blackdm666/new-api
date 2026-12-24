package model

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAffiliateTransferIsAtomicIdempotentAndAuditable(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 120)
	user.Quota = 3 * int(common.QuotaPerUnit)
	require.NoError(t, DB.Model(user).Update("quota", user.Quota).Error)
	amountCents := int64(200)
	amountQuota := 2 * int(common.QuotaPerUnit)

	record, err := user.TransferAffiliateCentsToQuotaWithRequestId(amountCents, "transfer-request-1")
	require.NoError(t, err)
	assert.Equal(t, user.Id, record.UserId)
	assert.Equal(t, amountCents, record.AmountCents)
	assert.Equal(t, amountQuota, record.AmountQuota)
	assert.Equal(t, int64(12_000), record.BalanceCentsBefore)
	assert.Equal(t, int64(11_800), record.BalanceCentsAfter)
	assert.Equal(t, 3*int(common.QuotaPerUnit), record.QuotaBefore)
	assert.Equal(t, 5*int(common.QuotaPerUnit), record.QuotaAfter)

	duplicate, err := user.TransferAffiliateCentsToQuotaWithRequestId(amountCents, "transfer-request-1")
	require.NoError(t, err)
	assert.Equal(t, record.Id, duplicate.Id)

	var count int64
	require.NoError(t, DB.Model(&AffiliateTransfer{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	fresh, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	account, err := GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, record.BalanceCentsAfter, account.AvailableCents)
	assert.Zero(t, fresh.AffQuota)
	assert.Equal(t, record.QuotaAfter, fresh.Quota)
}

func TestAffiliateTransferRejectsConflictAndPreservesBalance(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 2)
	amountCents := int64(100)
	amountQuota := int(common.QuotaPerUnit)
	_, err := user.TransferAffiliateCentsToQuotaWithRequestId(amountCents, "transfer-conflict")
	require.NoError(t, err)

	_, err = user.TransferAffiliateCentsToQuotaWithRequestId(2*amountCents, "transfer-conflict")
	assert.ErrorIs(t, err, ErrAffiliateTransferRequestConflict)
	_, err = user.TransferAffiliateCentsToQuotaWithRequestId(2*amountCents, "transfer-insufficient")
	assert.ErrorIs(t, err, ErrAffiliateTransferInsufficientBalance)

	var count int64
	require.NoError(t, DB.Model(&AffiliateTransfer{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
	fresh, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	account, err := GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(100), account.AvailableCents)
	assert.Zero(t, fresh.AffQuota)
	assert.Equal(t, amountQuota, fresh.Quota)
}

func TestAffiliateTransferRejectsWalletOverflowWithoutConsumingCommission(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 2)
	require.NoError(t, DB.Model(user).Update("quota", common.MaxWalletQuota-100).Error)

	_, err := user.TransferAffiliateCentsToQuotaWithRequestId(100, "transfer-wallet-overflow")
	require.ErrorIs(t, err, ErrWalletQuotaLimitExceeded)

	fresh, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	account, err := GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, common.MaxWalletQuota-100, fresh.Quota)
	assert.Equal(t, int64(200), account.AvailableCents)

	var count int64
	require.NoError(t, DB.Model(&AffiliateTransfer{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestListAffiliateTransfersSupportsAdminSearch(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 10)
	user.DisplayName = "Ledger User"
	require.NoError(t, DB.Model(user).Update("display_name", user.DisplayName).Error)
	_, err := user.TransferAffiliateCentsToQuotaWithRequestId(100, "transfer-searchable")
	require.NoError(t, err)

	rows, total, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{Keyword: "Ledger User"}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, rows, 1)
	assert.Equal(t, user.Username, rows[0].Username)
	assert.Equal(t, user.DisplayName, rows[0].DisplayName)

	rows, total, err = ListAffiliateTransfers(AffiliateTransferQueryOptions{UserId: user.Id}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	assert.Equal(t, user.Id, rows[0].UserId)
}

func TestLegacyInvitationQuotaIsNotWithdrawableCommission(t *testing.T) {
	truncateTables(t)
	user := &User{
		Username: "legacy-affiliate-reward",
		Status:   common.UserStatusEnabled,
		Role:     common.RoleCommonUser,
		AffQuota: 30 * int(common.QuotaPerUnit),
	}
	require.NoError(t, DB.Create(user).Error)

	account, err := GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Zero(t, account.AvailableCents)
	_, err = CreateAffiliatePayout(CreateAffiliatePayoutParams{
		UserId:        user.Id,
		RequestId:     "legacy-must-not-withdraw",
		AmountCents:   AffiliatePayoutMinimumCents,
		PaymentMethod: AffiliatePayoutMethodAlipay,
		AccountName:   "Legacy User",
		Account:       "legacy@example.com",
	})
	assert.ErrorIs(t, err, ErrAffiliatePayoutInsufficientBalance)

	require.NoError(t, TransferLegacyAffQuotaToQuota(user.Id, int(common.QuotaPerUnit)))
	fresh, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 29*int(common.QuotaPerUnit), fresh.AffQuota)
	assert.Equal(t, int(common.QuotaPerUnit), fresh.Quota)
	var transfers int64
	require.NoError(t, DB.Model(&AffiliateTransfer{}).Count(&transfers).Error)
	assert.Zero(t, transfers)
}

func TestAffiliateTransferReviewFreezesUntilApprovedOrRejected(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 10)
	setAffiliateOptionForTest(t, AffiliateTransferAutoApproveOptionKey, "false")
	quotaPerUnit := int(common.QuotaPerUnit)

	pending, err := user.TransferAffiliateCentsToQuotaWithRequestId(300, "transfer-review-1")
	require.NoError(t, err)
	assert.Equal(t, AffiliateTransferStatusPending, pending.Status)
	duplicate, err := user.TransferAffiliateCentsToQuotaWithRequestId(300, "transfer-review-1")
	require.NoError(t, err)
	assert.Equal(t, pending.Id, duplicate.Id)

	account, err := GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(700), account.AvailableCents)
	assert.Equal(t, int64(300), account.FrozenCents)
	fresh, err := GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Zero(t, fresh.Quota)

	_, err = ReviewAffiliateTransfer(pending.Id, 1, false, " ")
	assert.ErrorIs(t, err, ErrAffiliateTransferRejectionReasonRequired)
	approved, err := ReviewAffiliateTransfer(pending.Id, 1, true, "")
	require.NoError(t, err)
	assert.Equal(t, AffiliateTransferStatusApproved, approved.Status)
	assert.Equal(t, 1, approved.OperatorId)
	assert.Zero(t, approved.QuotaBefore)
	assert.Equal(t, 3*quotaPerUnit, approved.QuotaAfter)
	_, err = ReviewAffiliateTransfer(pending.Id, 1, true, "")
	assert.ErrorIs(t, err, ErrAffiliateTransferStatusInvalid)

	rejected, err := user.TransferAffiliateCentsToQuotaWithRequestId(200, "transfer-review-2")
	require.NoError(t, err)
	assert.ErrorIs(t, CancelAffiliateTransfer(rejected.Id, user.Id+1), ErrAffiliateTransferForbidden)
	reviewed, err := ReviewAffiliateTransfer(rejected.Id, 1, false, "self referral")
	require.NoError(t, err)
	assert.Equal(t, AffiliateTransferStatusRejected, reviewed.Status)
	assert.Equal(t, "self referral", reviewed.RejectReason)

	cancelled, err := user.TransferAffiliateCentsToQuotaWithRequestId(100, "transfer-review-3")
	require.NoError(t, err)
	require.NoError(t, CancelAffiliateTransfer(cancelled.Id, user.Id))
	assert.ErrorIs(t, CancelAffiliateTransfer(cancelled.Id, user.Id), ErrAffiliateTransferStatusInvalid)

	account, err = GetAffiliateAccount(user.Id)
	require.NoError(t, err)
	assert.Equal(t, int64(700), account.AvailableCents)
	assert.Zero(t, account.FrozenCents)
	fresh, err = GetUserById(user.Id, false)
	require.NoError(t, err)
	assert.Equal(t, 3*quotaPerUnit, fresh.Quota)
	pendingSummary, err := GetAffiliateTransferPendingSummary(0)
	require.NoError(t, err)
	assert.Zero(t, pendingSummary.Count)

	rows, total, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{Status: AffiliateTransferStatusRejected}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	assert.Equal(t, rejected.Id, rows[0].Id)
}

func TestAffiliateInviterRiskScoresSelfReferralAndHidesEvidenceFromUser(t *testing.T) {
	user := setupAffiliatePayoutTest(t, 10)
	require.NoError(t, LOG_DB.AutoMigrate(&AuditLog{}))
	t.Cleanup(func() {
		DB.Exec("DELETE FROM affiliate_commissions")
		LOG_DB.Exec("DELETE FROM audit_logs")
		LOG_DB.Exec("DELETE FROM logs")
	})
	quotaPerUnit := int(common.QuotaPerUnit)
	require.NoError(t, DB.Model(user).Updates(map[string]any{"username": "rainc", "created_at": int64(1_000_000), "used_quota": 0}).Error)
	selfAccount := &User{Username: "esun", AffCode: "risk-self", Email: "rainc0627@qq.com", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, InviterId: user.Id, CreatedAt: 1_000_360, UsedQuota: 90 * quotaPerUnit}
	friend := &User{Username: "friend-account", AffCode: "risk-friend", Email: "friend@example.com", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, InviterId: user.Id, CreatedAt: 9_000_000}
	require.NoError(t, DB.Create(selfAccount).Error)
	require.NoError(t, DB.Create(friend).Error)
	for i, inviteeId := range []int{selfAccount.Id, friend.Id} {
		require.NoError(t, DB.Create(&AffiliateCommission{InviterId: user.Id, InviteeId: inviteeId, TopUpId: 9000 + i, CommissionCents: 500, Status: AffiliateCommissionStatusApproved}).Error)
	}
	sessions := []struct {
		userId int
		ip     string
	}{
		{user.Id, "203.0.113.7"}, {selfAccount.Id, "203.0.113.7"},
		// A busy exit shared by more than four accounts must not count.
		{user.Id, "198.51.100.9"}, {friend.Id, "198.51.100.9"}, {9001, "198.51.100.9"}, {9002, "198.51.100.9"}, {9003, "198.51.100.9"},
		{user.Id, "10.0.0.8"}, {friend.Id, "10.0.0.8"},
	}
	for i, session := range sessions {
		require.NoError(t, DB.Create(&UserSession{SID: "risk-session-" + strconv.Itoa(i), UserID: session.userId, Status: "active", RefreshHash: "hash", LoginMethod: "password", IP: session.ip, UserAgent: "Mozilla/5.0 Test", ExpiresAt: 1, LastActiveAt: 1}).Error)
	}

	// Only invitees whose consumption is entirely video models get the signal;
	// error logs do not count as consumption.
	consumeLogs := []struct {
		userId    int
		logType   int
		modelName string
	}{
		{selfAccount.Id, LogTypeConsume, "veo-3.1-fast"}, {selfAccount.Id, LogTypeConsume, "claude-opus-5-5"},
		{friend.Id, LogTypeConsume, "veo-3.1-fast"}, {friend.Id, LogTypeConsume, "grok-imagine-video"}, {friend.Id, LogTypeError, "claude-opus-5-5"},
	}
	for _, row := range consumeLogs {
		require.NoError(t, LOG_DB.Create(&Log{UserId: row.userId, Type: row.logType, ModelName: row.modelName, Ip: "192.168.1.9", CreatedAt: 1}).Error)
	}

	score, detail, err := EvaluateAffiliateInviterRisk(user.Id)
	require.NoError(t, err)
	// shared IP 3 + same UA 1 + registered within a day 2 + idle inviter 2 + similar name 2
	assert.Equal(t, 10, score)
	assert.Equal(t, 2, detail.InviteeCount)
	assert.False(t, detail.SingleInvitee)
	assert.Zero(t, detail.InviteeClusterCount)
	assert.Equal(t, int64(1000), detail.SuspiciousCommissionCents)
	require.Len(t, detail.Pairs, 2)
	assert.Equal(t, friend.Id, detail.Pairs[1].InviteeId)
	assert.Equal(t, AffiliateRiskHighScore, detail.Pairs[1].Score)
	assert.Equal(t, []string{AffiliateRiskSignalVideoOnly}, detail.Pairs[1].Signals)
	assert.Equal(t, selfAccount.Id, detail.Pairs[0].InviteeId)
	assert.Equal(t, "203.0.113.7", detail.Pairs[0].SharedIp)
	assert.Equal(t, []string{AffiliateRiskSignalSharedIP, AffiliateRiskSignalSameUserAgent, AffiliateRiskSignalRegisteredClose, AffiliateRiskSignalInviterIdle, AffiliateRiskSignalSimilarName}, detail.Pairs[0].Signals)

	setAffiliateOptionForTest(t, AffiliateTransferAutoApproveOptionKey, "false")
	transfer, err := user.TransferAffiliateCentsToQuotaWithRequestId(100, "transfer-risk")
	require.NoError(t, err)
	require.NoError(t, EvaluateAffiliateTransferRisk(transfer.Id))
	adminRows, _, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{IncludeAdminRemarks: true}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.NotNil(t, adminRows[0].Risk)
	assert.Equal(t, 10, adminRows[0].RiskScore)
	userRows, _, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{UserId: user.Id}, &common.PageInfo{Page: 1, PageSize: 10})
	require.NoError(t, err)
	assert.Nil(t, userRows[0].Risk)
	assert.Zero(t, userRows[0].RiskScore)
}

func TestAffiliateRiskNameSimilarity(t *testing.T) {
	cases := []struct {
		inviter affiliateRiskUser
		invitee affiliateRiskUser
		similar bool
	}{
		{affiliateRiskUser{Username: "lee-x"}, affiliateRiskUser{Username: "lee-s"}, true},
		{affiliateRiskUser{Username: "1332537578", Email: "1332537578@qq.com"}, affiliateRiskUser{Username: "13216031237", Email: "us1332537578@qq.com"}, true},
		{affiliateRiskUser{Username: "ao15185338454"}, affiliateRiskUser{Email: "al15185338454@163.com"}, true},
		{affiliateRiskUser{Username: "liu12300", Email: "647603604@qq.com"}, affiliateRiskUser{Username: "ao15185338454", Email: "al15185338454@163.com"}, false},
		{affiliateRiskUser{Username: "google_1726"}, affiliateRiskUser{Username: "google_1727"}, false},
		{affiliateRiskUser{Username: "dong_soft", Email: "xizhudong@gmail.com"}, affiliateRiskUser{Username: "dong123", Email: "342877216@qq.com"}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.similar, affiliateRiskNamesSimilar(affiliateRiskNameTokens(tc.inviter), affiliateRiskNameTokens(tc.invitee)), "%s / %s", tc.inviter.Username, tc.invitee.Username)
	}
}

// TestAffiliateReviewIgnoreDatabaseMatrix covers the two review actions that
// neither approve nor reject, on every supported database: an ignored transfer
// keeps its amount frozen and stays pending for the requester, and an ignored
// promoter leaves the upgrade queue for that tier only.
func TestAffiliateReviewIgnoreDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			kind := common.DatabaseTypeSQLite
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "review-ignore.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
				kind = common.DatabaseTypeMySQL
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
				kind = common.DatabaseTypePostgreSQL
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			oldDB, oldLog := DB, LOG_DB
			oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(kind, kind)
			initCol()
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() {
				DB, LOG_DB = oldDB, oldLog
				common.SetDatabaseTypes(oldMain, oldLogType)
				initCol()
				_ = sqlDB.Close()
			})
			for range 2 {
				require.NoError(t, db.AutoMigrate(&User{}, &AffiliateAccount{}, &AffiliateCommission{}, &AffiliateUpgradeNotice{}, &AffiliateUpgradeIgnore{}, &AffiliateInviterRisk{}, &AffiliatePayout{}, &AffiliateTransfer{}))
			}
			for _, table := range []any{&AffiliateTransfer{}, &AffiliatePayout{}, &AffiliateUpgradeIgnore{}, &AffiliateUpgradeNotice{}, &AffiliateCommission{}, &AffiliateAccount{}, &User{}} {
				require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(table).Error)
			}
			originalQuotaPerUnit := common.QuotaPerUnit
			common.QuotaPerUnit = 500_000
			t.Cleanup(func() { common.QuotaPerUnit = originalQuotaPerUnit })
			enableAffiliateForTest(t)
			setAffiliateOptionForTest(t, AffiliateTransferAutoApproveOptionKey, "false")
			setAffiliateOptionForTest(t, AffiliateUpgradeInviteesThresholdOptionKey, "1")
			setAffiliateOptionForTest(t, AffiliateGoldUpgradeInviteesThresholdOptionKey, "2")
			page := &common.PageInfo{Page: 1, PageSize: 10}

			promoter := &User{Username: "ignore-promoter-" + dialect, AffCode: "ignore-promoter-" + dialect, Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(promoter).Error)
			require.NoError(t, db.Create(&AffiliateAccount{UserId: promoter.Id, AvailableCents: 1_000, LifetimeEarnedCents: 1_000}).Error)

			ignored, err := promoter.TransferAffiliateCentsToQuotaWithRequestId(300, "ignore-transfer-1-"+dialect)
			require.NoError(t, err)
			waiting, err := promoter.TransferAffiliateCentsToQuotaWithRequestId(200, "ignore-transfer-2-"+dialect)
			require.NoError(t, err)

			_, err = IgnoreAffiliateTransfer(ignored.Id, 99, strings.Repeat("长", 256))
			assert.ErrorIs(t, err, ErrAffiliateReviewNoteTooLong)
			stored, err := IgnoreAffiliateTransfer(ignored.Id, 99, " self referral ")
			require.NoError(t, err)
			assert.Equal(t, promoter.Id, stored.UserId)
			_, err = IgnoreAffiliateTransfer(ignored.Id, 99, "")
			assert.ErrorIs(t, err, ErrAffiliateTransferStatusInvalid)
			_, err = ReviewAffiliateTransfer(ignored.Id, 99, true, "")
			assert.ErrorIs(t, err, ErrAffiliateTransferStatusInvalid)
			_, err = ReviewAffiliateTransfer(ignored.Id, 99, false, "late rejection")
			assert.ErrorIs(t, err, ErrAffiliateTransferStatusInvalid)
			// The requester sees the transfer as pending, so the refusal to cancel
			// does not claim that it was processed.
			assert.ErrorIs(t, CancelAffiliateTransfer(ignored.Id, promoter.Id), ErrAffiliateTransferCancelClosed)

			// The ignored amount stays frozen: not credited, not returned.
			account, err := GetAffiliateAccount(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, int64(500), account.AvailableCents)
			assert.Equal(t, int64(500), account.FrozenCents)
			fresh, err := GetUserById(promoter.Id, false)
			require.NoError(t, err)
			assert.Zero(t, fresh.Quota)

			adminQueue, err := GetAffiliateTransferPendingSummary(0)
			require.NoError(t, err)
			assert.Equal(t, AffiliateTransferPendingSummary{Count: 1, Cents: 200}, adminQueue)
			ownPending, err := GetAffiliateTransferPendingSummary(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, AffiliateTransferPendingSummary{Count: 2, Cents: 500}, ownPending)

			adminPending, _, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{IncludeAdminRemarks: true, Status: AffiliateTransferStatusPending}, page)
			require.NoError(t, err)
			require.Len(t, adminPending, 1)
			assert.Equal(t, waiting.Id, adminPending[0].Id)
			adminIgnored, _, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{IncludeAdminRemarks: true, Status: AffiliateTransferStatusIgnored}, page)
			require.NoError(t, err)
			require.Len(t, adminIgnored, 1)
			assert.Equal(t, AffiliateTransferStatusIgnored, adminIgnored[0].Status)
			assert.Equal(t, "self referral", adminIgnored[0].RejectReason)
			assert.Equal(t, 99, adminIgnored[0].OperatorId)
			assert.Positive(t, adminIgnored[0].ReviewedTime)

			ownRows, ownTotal, err := ListAffiliateTransfers(AffiliateTransferQueryOptions{UserId: promoter.Id, Status: AffiliateTransferStatusPending, PresentIgnoredAsPending: true}, page)
			require.NoError(t, err)
			assert.Equal(t, int64(2), ownTotal)
			for _, row := range ownRows {
				assert.Equal(t, AffiliateTransferStatusPending, row.Status)
				assert.Empty(t, row.RejectReason)
				assert.Zero(t, row.ReviewedTime)
				assert.Zero(t, row.OperatorId)
			}

			// One paying invitee reaches the advanced threshold set above.
			require.NoError(t, db.Create(&AffiliateCommission{InviterId: promoter.Id, InviteeId: 9_001, TopUpId: 9_001, TradeNo: "ignore-upgrade-1", Status: AffiliateCommissionStatusApproved, TopUpAmountCents: 1_000}).Error)
			candidates, total, err := ListAffiliateUpgradeCandidates(page)
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			assert.Equal(t, AffiliatePromoterGroupAdvanced, candidates[0].NextGroup)

			assert.ErrorIs(t, IgnoreAffiliateUpgrade(promoter.Id, AffiliatePromoterGroupGold, 99, ""), ErrAffiliateUpgradeNotEligible)
			assert.ErrorIs(t, IgnoreAffiliateUpgrade(promoter.Id, AffiliatePromoterGroupAdvanced, 99, strings.Repeat("长", 256)), ErrAffiliateReviewNoteTooLong)
			bystander := &User{Username: "ignore-bystander-" + dialect, AffCode: "ignore-bystander-" + dialect, Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(bystander).Error)
			assert.ErrorIs(t, IgnoreAffiliateUpgrade(bystander.Id, AffiliatePromoterGroupAdvanced, 99, ""), ErrAffiliateUpgradeNotEligible)

			require.NoError(t, IgnoreAffiliateUpgrade(promoter.Id, AffiliatePromoterGroupAdvanced, 99, " single alt account "))
			require.NoError(t, IgnoreAffiliateUpgrade(promoter.Id, AffiliatePromoterGroupAdvanced, 98, "repeat click"))
			ignores := []AffiliateUpgradeIgnore{}
			require.NoError(t, db.Find(&ignores).Error)
			require.Len(t, ignores, 1)
			assert.Equal(t, AffiliatePromoterGroupAdvanced, ignores[0].TargetGroup)
			assert.Equal(t, "single alt account", ignores[0].Note)
			assert.Equal(t, 99, ignores[0].OperatorId)

			_, total, err = ListAffiliateUpgradeCandidates(page)
			require.NoError(t, err)
			assert.Zero(t, total)
			fresh, err = GetUserById(promoter.Id, false)
			require.NoError(t, err)
			assert.Equal(t, AffiliatePromoterGroupDefault, fresh.Group)

			// The ignore is per tier: once the promoter qualifies for the next
			// tier, they are listed for review again.
			require.NoError(t, db.Model(&User{}).Where("id = ?", promoter.Id).Update("group", AffiliatePromoterGroupAdvanced).Error)
			require.NoError(t, db.Create(&AffiliateCommission{InviterId: promoter.Id, InviteeId: 9_002, TopUpId: 9_002, TradeNo: "ignore-upgrade-2", Status: AffiliateCommissionStatusApproved, TopUpAmountCents: 1_000}).Error)
			candidates, total, err = ListAffiliateUpgradeCandidates(page)
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			assert.Equal(t, AffiliatePromoterGroupGold, candidates[0].NextGroup)

			// Rebuilding a lost ledger row keeps the ignored transfer and a closed
			// payout frozen instead of handing the amounts back.
			require.NoError(t, db.Create(&AffiliatePayout{UserId: promoter.Id, RequestId: "ignore-closed-payout-" + dialect, AmountCents: 100, Status: AffiliatePayoutStatusClosed, AccountName: "test"}).Error)
			require.NoError(t, db.Model(&AffiliateCommission{}).Where("trade_no = ?", "ignore-upgrade-1").Update("commission_cents", 1_000).Error)
			require.NoError(t, db.Where("user_id = ?", promoter.Id).Delete(&AffiliateAccount{}).Error)
			require.NoError(t, backfillAffiliateAccounts())
			account, err = GetAffiliateAccount(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, int64(400), account.AvailableCents)
			assert.Equal(t, int64(600), account.FrozenCents)
			assert.Equal(t, int64(1_000), account.LifetimeEarnedCents)
		})
	}
}

// TestAffiliateRiskEvidenceDatabaseMatrix covers the kept self-referral
// evidence on every supported database: the two tables are added to a database
// that already holds referral data, a later evaluation keeps what an earlier
// one saw after sessions and logs are gone, fresh contradicting data clears it,
// and reviewers get the stored score on payouts and tier upgrades.
func TestAffiliateRiskEvidenceDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			kind := common.DatabaseTypeSQLite
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "risk-evidence.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
				kind = common.DatabaseTypeMySQL
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.Open(dsn)
				kind = common.DatabaseTypePostgreSQL
			}
			db, err := gorm.Open(driver, &gorm.Config{})
			require.NoError(t, err)
			oldDB, oldLog := DB, LOG_DB
			oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(kind, kind)
			initCol()
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() {
				DB, LOG_DB = oldDB, oldLog
				common.SetDatabaseTypes(oldMain, oldLogType)
				initCol()
				_ = sqlDB.Close()
			})

			// Start from the schema of the latest release, with referral data in it.
			released := []any{&User{}, &UserSession{}, &Log{}, &AuditLog{}, &Channel{}, &AffiliateAccount{}, &AffiliateCommission{}, &AffiliateUpgradeNotice{}, &AffiliateUpgradeIgnore{}, &AffiliatePayout{}, &AffiliateTransfer{}}
			require.NoError(t, db.Migrator().DropTable(&AffiliateInviterRisk{}, &AffiliateRiskEvidence{}))
			require.NoError(t, db.AutoMigrate(released...))
			for _, table := range released {
				require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Unscoped().Delete(table).Error)
			}
			originalQuotaPerUnit := common.QuotaPerUnit
			common.QuotaPerUnit = 500_000
			t.Cleanup(func() { common.QuotaPerUnit = originalQuotaPerUnit })
			quotaPerUnit := int(common.QuotaPerUnit)
			enableAffiliateForTest(t)
			setAffiliateOptionForTest(t, AffiliateUpgradeInviteesThresholdOptionKey, "2")
			setAffiliateOptionForTest(t, AffiliateGoldUpgradeInviteesThresholdOptionKey, "3")
			page := &common.PageInfo{Page: 1, PageSize: 10}

			promoter := &User{Username: "rainc", AffCode: "evidence-promoter", Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, CreatedAt: 1_000_000}
			require.NoError(t, db.Create(promoter).Error)
			selfAccount := &User{Username: "esun", AffCode: "evidence-self", Email: "rainc0627@qq.com", Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, InviterId: promoter.Id, CreatedAt: 1_000_360, UsedQuota: 90 * quotaPerUnit}
			friend := &User{Username: "friend-account", AffCode: "evidence-friend", Email: "friend@example.com", Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, InviterId: promoter.Id, CreatedAt: 9_000_000}
			require.NoError(t, db.Create(selfAccount).Error)
			require.NoError(t, db.Create(friend).Error)
			require.NoError(t, db.Create(&AffiliateCommission{InviterId: promoter.Id, InviteeId: selfAccount.Id, TopUpId: 9_101, TradeNo: "evidence-self", Status: AffiliateCommissionStatusApproved, TopUpAmountCents: 9_000, CommissionCents: 500}).Error)
			require.NoError(t, db.Create(&AffiliateCommission{InviterId: promoter.Id, InviteeId: friend.Id, TopUpId: 9_102, TradeNo: "evidence-friend", Status: AffiliateCommissionStatusApproved, TopUpAmountCents: 1_000, CommissionCents: 500}).Error)
			require.NoError(t, db.Create(&AffiliateAccount{UserId: promoter.Id, AvailableCents: 900, FrozenCents: 100, LifetimeEarnedCents: 1_000}).Error)
			require.NoError(t, db.Create(&AffiliatePayout{UserId: promoter.Id, RequestId: "evidence-payout", AmountCents: 100, Status: AffiliatePayoutStatusPending, AccountName: "test"}).Error)
			shareSession := func(sid string, userId int) {
				require.NoError(t, db.Create(&UserSession{SID: sid, UserID: userId, Status: "active", RefreshHash: "hash", LoginMethod: "password", IP: "203.0.113.7", UserAgent: "Mozilla/5.0 Test", ExpiresAt: 1, LastActiveAt: 1}).Error)
			}
			shareSession("evidence-promoter", promoter.Id)
			shareSession("evidence-self", selfAccount.Id)
			require.NoError(t, db.Create(&Log{UserId: selfAccount.Id, Type: LogTypeConsume, ModelName: "claude-opus-5-5", Ip: "192.168.1.9", CreatedAt: 1}).Error)
			require.NoError(t, db.Create(&Log{UserId: friend.Id, Type: LogTypeConsume, ModelName: "veo-3.1-fast", Ip: "192.168.1.9", CreatedAt: 1}).Error)

			// The upgrade adds the two tables and leaves the existing data alone.
			for range 2 {
				require.NoError(t, db.AutoMigrate(&AffiliateInviterRisk{}, &AffiliateRiskEvidence{}))
			}
			var commissionCount int64
			require.NoError(t, db.Model(&AffiliateCommission{}).Count(&commissionCount).Error)
			assert.Equal(t, int64(2), commissionCount)
			adminPayouts, _, err := ListAffiliatePayouts(AffiliatePayoutQueryOptions{IncludeAdminRemarks: true}, page)
			require.NoError(t, err)
			require.Len(t, adminPayouts, 1)
			assert.Zero(t, adminPayouts[0].RiskEvaluatedTime)
			assert.Nil(t, adminPayouts[0].Risk)

			selfSignals := []string{AffiliateRiskSignalSharedIP, AffiliateRiskSignalSameUserAgent, AffiliateRiskSignalRegisteredClose, AffiliateRiskSignalInviterIdle, AffiliateRiskSignalSimilarName}
			score, detail, err := EvaluateAffiliateInviterRisk(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, 10, score)
			assert.Equal(t, int64(1_000), detail.TotalCommissionCents)
			assert.Equal(t, int64(1_000), detail.SuspiciousCommissionCents)
			require.Len(t, detail.Pairs, 2)
			assert.Equal(t, selfSignals, detail.Pairs[0].Signals)
			assert.Equal(t, "203.0.113.7", detail.Pairs[0].SharedIp)
			assert.Positive(t, detail.Pairs[0].EvidenceTime)
			assert.Equal(t, []string{AffiliateRiskSignalVideoOnly}, detail.Pairs[1].Signals)

			// Sessions and logs expire and the alt account is renamed: the
			// evidence recorded above still counts.
			require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&UserSession{}).Error)
			require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&Log{}).Error)
			require.NoError(t, db.Model(&User{}).Where("id = ?", selfAccount.Id).Updates(map[string]any{"username": "zzz-renamed", "email": "other@example.com"}).Error)
			firstSeen := detail.Pairs[0].EvidenceTime
			score, detail, err = EvaluateAffiliateInviterRisk(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, 10, score)
			require.Len(t, detail.Pairs, 2)
			assert.Equal(t, "zzz-renamed", detail.Pairs[0].InviteeUsername)
			assert.Equal(t, selfSignals, detail.Pairs[0].Signals)
			assert.Equal(t, "203.0.113.7", detail.Pairs[0].SharedIp)
			assert.Equal(t, firstSeen, detail.Pairs[0].EvidenceTime)
			assert.Equal(t, []string{AffiliateRiskSignalVideoOnly}, detail.Pairs[1].Signals)

			// Fresh usage settles the video-only signal: the friend now uses a
			// chat model too.
			require.NoError(t, db.Create(&Log{UserId: friend.Id, Type: LogTypeConsume, ModelName: "claude-opus-5-5", Ip: "192.168.1.9", CreatedAt: 2}).Error)
			score, detail, err = EvaluateAffiliateInviterRisk(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, 10, score)
			require.Len(t, detail.Pairs, 1)
			assert.Equal(t, selfAccount.Id, detail.Pairs[0].InviteeId)
			assert.Equal(t, int64(500), detail.SuspiciousCommissionCents)

			// Both accounts are still on the recorded IP, but it is now a busy
			// exit shared by more than four accounts: the IP evidence is dropped.
			shareSession("evidence-promoter-2", promoter.Id)
			shareSession("evidence-self-2", selfAccount.Id)
			for i, userId := range []int{9_001, 9_002, 9_003} {
				shareSession("evidence-busy-"+strconv.Itoa(i), userId)
			}
			score, detail, err = EvaluateAffiliateInviterRisk(promoter.Id)
			require.NoError(t, err)
			assert.Equal(t, 6, score)
			require.Len(t, detail.Pairs, 1)
			assert.Equal(t, []string{AffiliateRiskSignalRegisteredClose, AffiliateRiskSignalInviterIdle, AffiliateRiskSignalSimilarName}, detail.Pairs[0].Signals)
			assert.Empty(t, detail.Pairs[0].SharedIp)
			assert.Zero(t, detail.Pairs[0].EvidenceTime)
			var evidenceCount int64
			require.NoError(t, db.Model(&AffiliateRiskEvidence{}).Count(&evidenceCount).Error)
			assert.Equal(t, int64(2), evidenceCount)

			// Reviewers see the stored score on the payout and the tier upgrade;
			// the requester does not.
			adminPayouts, _, err = ListAffiliatePayouts(AffiliatePayoutQueryOptions{IncludeAdminRemarks: true}, page)
			require.NoError(t, err)
			require.Len(t, adminPayouts, 1)
			assert.Equal(t, 6, adminPayouts[0].RiskScore)
			assert.Positive(t, adminPayouts[0].RiskEvaluatedTime)
			require.NotNil(t, adminPayouts[0].Risk)
			assert.Equal(t, int64(1_000), adminPayouts[0].Risk.TotalCommissionCents)
			ownPayouts, _, err := ListAffiliatePayouts(AffiliatePayoutQueryOptions{UserId: promoter.Id}, page)
			require.NoError(t, err)
			require.Len(t, ownPayouts, 1)
			assert.Zero(t, ownPayouts[0].RiskScore)
			assert.Zero(t, ownPayouts[0].RiskEvaluatedTime)
			assert.Nil(t, ownPayouts[0].Risk)

			candidates, total, err := ListAffiliateUpgradeCandidates(page)
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			assert.Equal(t, 6, candidates[0].RiskScore)
			require.NotNil(t, candidates[0].Risk)
			assert.Equal(t, int64(10_000), candidates[0].EffectiveTopUpAmountCents)
			assert.Equal(t, int64(9_000), candidates[0].TopInviteeTopUpAmountCents)

			// A promoter reviewed before this release starts from what those
			// balance transfer reviews recorded, although nothing is left to
			// observe; that history is read once only.
			veteran := &User{Username: "veteran", AffCode: "evidence-veteran", Email: "veteran@example.com", Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, CreatedAt: 2_000_000, UsedQuota: 90 * quotaPerUnit}
			require.NoError(t, db.Create(veteran).Error)
			veteranAlt := &User{Username: "unrelated-name", AffCode: "evidence-veteran-alt", Email: "alt@example.org", Group: AffiliatePromoterGroupDefault, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, InviterId: veteran.Id, CreatedAt: 8_000_000}
			require.NoError(t, db.Create(veteranAlt).Error)
			require.NoError(t, db.Create(&AffiliateCommission{InviterId: veteran.Id, InviteeId: veteranAlt.Id, TopUpId: 9_103, TradeNo: "evidence-veteran", Status: AffiliateCommissionStatusApproved, TopUpAmountCents: 1_000, CommissionCents: 300}).Error)
			reviewedSignals := []string{AffiliateRiskSignalSharedIP, AffiliateRiskSignalSameUserAgent, AffiliateRiskSignalSimilarName}
			recorded, err := common.Marshal(AffiliateRiskDetail{InviteeCount: 1, SingleInvitee: true, Pairs: []AffiliateRiskPair{{InviteeId: veteranAlt.Id, Score: 6, Signals: reviewedSignals, SharedIp: "198.51.100.5"}}})
			require.NoError(t, err)
			reviewedTransfer := &AffiliateTransfer{UserId: veteran.Id, RequestId: "evidence-veteran-transfer", AmountCents: 100, Status: AffiliateTransferStatusCancelled, RiskScore: 7, RiskDetail: string(recorded), RiskEvaluatedTime: 1_700_000_000}
			require.NoError(t, db.Create(reviewedTransfer).Error)
			score, detail, err = EvaluateAffiliateInviterRisk(veteran.Id)
			require.NoError(t, err)
			assert.Equal(t, 7, score)
			require.Len(t, detail.Pairs, 1)
			assert.Equal(t, reviewedSignals, detail.Pairs[0].Signals)
			assert.Equal(t, "198.51.100.5", detail.Pairs[0].SharedIp)
			assert.Equal(t, int64(1_700_000_000), detail.Pairs[0].EvidenceTime)

			recorded, err = common.Marshal(AffiliateRiskDetail{InviteeCount: 1, Pairs: []AffiliateRiskPair{{InviteeId: veteranAlt.Id, Score: 11, Signals: append(slices.Clone(reviewedSignals), AffiliateRiskSignalVideoOnly), SharedIp: "198.51.100.5"}}})
			require.NoError(t, err)
			require.NoError(t, db.Model(&AffiliateTransfer{}).Where("id = ?", reviewedTransfer.Id).Update("risk_detail", string(recorded)).Error)
			score, detail, err = EvaluateAffiliateInviterRisk(veteran.Id)
			require.NoError(t, err)
			assert.Equal(t, 7, score)
			require.Len(t, detail.Pairs, 1)
			assert.Equal(t, reviewedSignals, detail.Pairs[0].Signals)
		})
	}
}
