package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 88api: users must see all of their own top-ups, not only the last 30 days,
// so receipts of early orders stay downloadable.
func TestUserTopUpsIncludeOrdersOlderThan30Days(t *testing.T) {
	truncateTables(t)

	now := common.GetTimestamp()
	day := int64(24 * 60 * 60)
	orders := []*TopUp{
		{UserId: 7001, Amount: 100, Money: 99, TradeNo: "USR7001OLD60", PaymentMethod: "alipay", CreateTime: now - 60*day, Status: common.TopUpStatusSuccess},
		{UserId: 7001, Amount: 100, Money: 99, TradeNo: "USR7001OLD400", PaymentMethod: "alipay", CreateTime: now - 400*day, Status: common.TopUpStatusSuccess},
		{UserId: 7001, Amount: 100, Money: 99, TradeNo: "USR7001NEW", PaymentMethod: "alipay", CreateTime: now - day, Status: common.TopUpStatusSuccess},
		{UserId: 7002, Amount: 100, Money: 99, TradeNo: "USR7002OTHER", PaymentMethod: "alipay", CreateTime: now - 60*day, Status: common.TopUpStatusSuccess},
	}
	for _, o := range orders {
		require.NoError(t, o.Insert())
	}

	page := &common.PageInfo{Page: 1, PageSize: 10}
	list, total, err := GetUserTopUps(7001, page)
	require.NoError(t, err)
	assert.EqualValues(t, 3, total)
	require.Len(t, list, 3)
	got := map[string]bool{}
	for _, o := range list {
		assert.Equal(t, 7001, o.UserId)
		got[o.TradeNo] = true
	}
	assert.True(t, got["USR7001OLD60"])
	assert.True(t, got["USR7001OLD400"])
	assert.False(t, got["USR7002OTHER"])

	found, total, err := SearchUserTopUps(7001, "USR7001OLD400", page)
	require.NoError(t, err)
	assert.EqualValues(t, 1, total)
	require.Len(t, found, 1)
	assert.Equal(t, "USR7001OLD400", found[0].TradeNo)

	none, _, err := SearchUserTopUps(7001, "USR7002OTHER", page)
	require.NoError(t, err)
	assert.Empty(t, none)
}
