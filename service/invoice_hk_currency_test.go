package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testInvoiceEpayKey = "epay-merchant-key-test"

type fakeInvoiceCurrencyServers struct {
	mu      sync.Mutex
	charged map[string]int64 // out_trade_no → HKD cents charged by the gateway
	missing map[string]bool  // orders the gateway does not know
	down    bool
	refuse  string // error message answered with code -1 for every order
	days    []string
	queries int
}

func (f *fakeInvoiceCurrencyServers) rateDays() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.days...)
}

// withInvoiceHongKongCurrencyServers points the bill at a fake epay gateway
// and a fake CNY→HKD rate source answering rate.
func withInvoiceHongKongCurrencyServers(t *testing.T, rate string) *fakeInvoiceCurrencyServers {
	t.Helper()
	fake := &fakeInvoiceCurrencyServers{charged: map[string]int64{}, missing: map[string]bool{}}
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.queries++
		if fake.down {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.Method != http.MethodPost || r.URL.Query().Get("s") != "pay/query" || r.ParseForm() != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		params := map[string]string{}
		for name := range r.PostForm {
			params[name] = r.PostForm.Get(name)
		}
		if params["pid"] != "1002" || params["sign_type"] != "MD5" || params["with_pay_amount"] != "1" ||
			params["sign"] != invoiceEpaySign(params, testInvoiceEpayKey) {
			fmt.Fprint(w, `{"code":-3,"msg":"MD5签名校验失败"}`)
			return
		}
		order := params["out_trade_no"]
		if fake.refuse != "" {
			fmt.Fprintf(w, `{"code":-1,"msg":%q}`, fake.refuse)
			return
		}
		if fake.missing[order] {
			fmt.Fprint(w, `{"code":-1,"msg":"订单号不存在"}`)
			return
		}
		if cents, ok := fake.charged[order]; ok {
			fmt.Fprintf(w, `{"code":0,"status":1,"money":"875.00","pay_currency":"HKD","pay_amount_minor":"%d"}`, cents)
			return
		}
		fmt.Fprint(w, `{"code":0,"status":1,"money":"875.00"}`)
	}))
	rates := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fake.mu.Lock()
		fake.days = append(fake.days, r.URL.Query().Get("date"))
		fake.mu.Unlock()
		fmt.Fprintf(w, `{"date":%q,"base":"CNY","quote":"HKD","rate":%s}`, r.URL.Query().Get("date"), rate)
	}))
	previousURL, previousGateway := invoiceHongKongFXURL, invoiceHongKongGatewayURL
	previousID, previousKey := operation_setting.EpayId, operation_setting.EpayKey
	t.Cleanup(func() {
		gateway.Close()
		rates.Close()
		invoiceHongKongFXURL, invoiceHongKongGatewayURL = previousURL, previousGateway
		operation_setting.EpayId, operation_setting.EpayKey = previousID, previousKey
	})
	invoiceHongKongFXURL = rates.URL
	invoiceHongKongGatewayURL = func() string { return gateway.URL }
	operation_setting.EpayId, operation_setting.EpayKey = "1002", testInvoiceEpayKey
	return fake
}

func TestInvoiceHongKongBillLines(t *testing.T) {
	fake := withInvoiceHongKongCurrencyServers(t, "1.1783")
	paidAt := time.Date(2026, 12, 2, 6, 29, 58, 0, time.UTC).Unix() // 14:29 in Hong Kong
	order := func(tradeNo, method, provider string, money float64) *model.TopUp {
		return &model.TopUp{TradeNo: tradeNo, PaymentMethod: method, PaymentProvider: provider, Money: money,
			CompleteTime: paidAt, Status: common.TopUpStatusSuccess}
	}
	fake.charged["USR1NOGLOBAL"] = 111939
	fake.missing["USR1NOOLD"] = true

	lines, err := invoiceHongKongBillLines(context.Background(), []*model.TopUp{
		order("USR1NOGLOBAL", paymentMethodAlipayGlobal, model.PaymentProviderEpay, 950),
		order("USR1NOSTRIPE", "88fkstripe", model.PaymentProviderEpay, 499.8),
		order("USR1NOOLD", "alipay", "", 100),
		order("USR1NOWAFFO", "waffo", model.PaymentProviderWaffo, 10),
	})
	require.NoError(t, err)
	require.Len(t, lines, 4)
	assert.Equal(t, int64(111939), lines[0].Cents, "Alipay Global is billed at the HKD Antom charged")
	assert.Empty(t, lines[0].Note)
	assert.Equal(t, int64(58891), lines[1].Cents, "49,980 × 1.1783 = 58,891.13")
	assert.Equal(t, "按 2026-12-02 匯率 1 CNY = 1.1783 HKD 折算自 CNY 499.80", lines[1].Note)
	assert.Equal(t, int64(11783), lines[2].Cents, "an order the gateway no longer has is converted")
	assert.Equal(t, int64(1178), lines[3].Cents, "other providers are converted without asking the gateway")
	assert.Equal(t, []string{"2026-12-02"}, fake.rateDays())
	assert.Equal(t, 3, fake.queries, "only epay orders are looked up")

	// Alipay Global must not fall back to a converted amount.
	fake.down = true
	_, err = invoiceHongKongBillLines(context.Background(), []*model.TopUp{order("USR1NOGLOBAL", paymentMethodAlipayGlobal, model.PaymentProviderEpay, 950)})
	assert.Error(t, err)
	fake.down = false
	_, err = invoiceHongKongBillLines(context.Background(), []*model.TopUp{order("USR1NOUNKNOWN", paymentMethodAlipayGlobal, model.PaymentProviderEpay, 950)})
	assert.Error(t, err, "a gateway reply without the charged amount leaves the bill to finance")
}

// The gateway deletes orders after 14 days. A request with such an Alipay
// Global order is still billed: the kept order at the charged amount, the
// deleted one converted from our own CNY price.
func TestInvoiceHongKongBillLinesConvertsPurgedAlipayGlobalOrder(t *testing.T) {
	fake := withInvoiceHongKongCurrencyServers(t, "1.1777")
	order := func(tradeNo string, money float64, paidAt time.Time) *model.TopUp {
		return &model.TopUp{TradeNo: tradeNo, PaymentMethod: paymentMethodAlipayGlobal, PaymentProvider: model.PaymentProviderEpay,
			Money: money, CompleteTime: paidAt.Unix(), Status: common.TopUpStatusSuccess}
	}
	kept := order("USR1NOKEPT", 490, time.Date(2026, 12, 20, 11, 34, 2, 0, time.UTC))
	purged := order("USR1NOPURGED", 950, time.Date(2026, 11, 24, 7, 12, 8, 0, time.UTC))
	fake.charged[kept.TradeNo] = 56851
	fake.missing[purged.TradeNo] = true

	lines, err := invoiceHongKongBillLines(context.Background(), []*model.TopUp{kept, purged})
	require.NoError(t, err)
	require.Len(t, lines, 2)
	assert.Equal(t, int64(56851), lines[0].Cents)
	assert.Empty(t, lines[0].Note)
	assert.Equal(t, int64(111882), lines[1].Cents, "95,000 × 1.1777 = 111,881.5")
	assert.Equal(t, "按 2026-11-24 匯率 1 CNY = 1.1777 HKD 折算自 CNY 950.00", lines[1].Note)
	assert.Equal(t, []string{"2026-11-24"}, fake.rateDays())

	// Any other refusal is not a deleted order, even with the same code.
	fake.refuse = "MD5签名校验失败"
	_, err = invoiceHongKongBillLines(context.Background(), []*model.TopUp{purged})
	assert.ErrorContains(t, err, "MD5签名校验失败")
}

func TestInvoiceEpaySign(t *testing.T) {
	// md5("out_trade_no=A&pid=1&timestamp=2&with_pay_amount=1" + "k")
	params := map[string]string{"pid": "1", "out_trade_no": "A", "timestamp": "2", "with_pay_amount": "1", "empty": "", "sign_type": "MD5"}
	assert.Equal(t, "d86fb8a00ab6926530a383dd19ed0124", invoiceEpaySign(params, "k"))
}
