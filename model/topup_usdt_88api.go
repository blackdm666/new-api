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
