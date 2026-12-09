package model

import "github.com/QuantumNous/new-api/common"

// CountRecentPendingTopUps counts a user's unpaid top-up orders of one payment
// method created at or after since (88API: limits open USDT orders).
func CountRecentPendingTopUps(userId int, paymentMethod string, since int64) (int64, error) {
	var count int64
	err := DB.Model(&TopUp{}).
		Where("user_id = ? AND payment_method = ? AND status = ? AND create_time >= ?", userId, paymentMethod, common.TopUpStatusPending, since).
		Count(&count).Error
	return count, err
}

// HasPaidTopUp reports whether the user has completed at least one top-up paid
// with real money (88API: the USDT top-up API is limited to paying customers).
func HasPaidTopUp(userId int) (bool, error) {
	var count int64
	err := DB.Model(&TopUp{}).
		Where("user_id = ? AND status = ? AND money > 0 AND payment_provider <> ?", userId, common.TopUpStatusSuccess, PaymentProviderBalance).
		Limit(1).
		Count(&count).Error
	return count > 0, err
}
