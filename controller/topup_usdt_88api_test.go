package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

const usdtTestCheckoutPage = `<main data-trade-id="202612091796823376917830" data-expiration="1796826977000" data-redirect="https://zf.example/pay/return/1/">
<button class="amount-button" id="copyAmount" type="button" data-copy="15.38" aria-label="copy">15.38</button>
<button class="address-button" type="button" data-copy="TQuJpTAEmKCmcj6kJBtrnMpsM5PqKMgY25">TQuJ…</button></main>`

type fakeUSDTGateway struct {
	server      *httptest.Server
	checkoutURL string
	mapiForm    url.Values
	mapiCalls   atomic.Int32
}

func newFakeUSDTGateway(t *testing.T) *fakeUSDTGateway {
	t.Helper()
	gateway := &fakeUSDTGateway{}
	mux := http.NewServeMux()
	mux.HandleFunc("/mapi.php", func(w http.ResponseWriter, r *http.Request) {
		gateway.mapiCalls.Add(1)
		require.NoError(t, r.ParseForm())
		gateway.mapiForm = r.PostForm
		_, _ = w.Write([]byte(`{"code":1,"trade_no":"GW1","payurl":"` + gateway.server.URL + `/pay/submit/GW1/"}`))
	})
	mux.HandleFunc("/pay/submit/GW1/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<script>window.location.replace('` + gateway.checkoutURL + `');</script>`))
	})
	mux.HandleFunc("/pay/checkout-counter/T1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(usdtTestCheckoutPage))
	})
	gateway.server = httptest.NewServer(mux)
	gateway.checkoutURL = "/pay/checkout-counter/T1"
	t.Cleanup(gateway.server.Close)
	return gateway
}

func configureUSDTTopUpTest(t *testing.T, gatewayURL string) {
	t.Helper()
	setupAntomControllerDB(t)
	// InitLogDB points LOG_DB at DB and sets the dialect column names that the
	// user-group lookup needs; skip its master-only audit migration.
	t.Setenv("LOG_SQL_DSN", "")
	originalMaster := common.IsMasterNode
	common.IsMasterNode = false
	require.NoError(t, model.InitLogDB())
	common.IsMasterNode = originalMaster
	paymentSetting := operation_setting.GetPaymentSetting()
	originals := struct {
		payAddress, epayID, epayKey, callback, server string
		payMethods                                    []map[string]string
		minTopUp                                      int
		price                                         float64
		confirmed                                     bool
		termsVersion                                  string
		displayType                                   string
	}{
		operation_setting.PayAddress, operation_setting.EpayId, operation_setting.EpayKey,
		operation_setting.CustomCallbackAddress, system_setting.ServerAddress,
		operation_setting.PayMethods, operation_setting.MinTopUp, operation_setting.Price,
		paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion,
		operation_setting.GetGeneralSetting().QuotaDisplayType,
	}
	t.Cleanup(func() {
		operation_setting.PayAddress = originals.payAddress
		operation_setting.EpayId = originals.epayID
		operation_setting.EpayKey = originals.epayKey
		operation_setting.CustomCallbackAddress = originals.callback
		system_setting.ServerAddress = originals.server
		operation_setting.PayMethods = originals.payMethods
		operation_setting.MinTopUp = originals.minTopUp
		operation_setting.Price = originals.price
		paymentSetting.ComplianceConfirmed = originals.confirmed
		paymentSetting.ComplianceTermsVersion = originals.termsVersion
		operation_setting.GetGeneralSetting().QuotaDisplayType = originals.displayType
	})
	operation_setting.PayAddress = gatewayURL
	operation_setting.EpayId = "1001"
	operation_setting.EpayKey = "epay-test-key"
	operation_setting.CustomCallbackAddress = "https://api.merchant.example"
	system_setting.ServerAddress = "https://merchant.example"
	operation_setting.PayMethods = []map[string]string{{"name": "USDT", "type": "usdt.trc20", "min_topup": "100"}}
	operation_setting.MinTopUp = 10
	operation_setting.Price = 1
	paymentSetting.ComplianceConfirmed = true
	paymentSetting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY

	require.NoError(t, model.DB.Create(&model.User{Id: 7, Username: "usdt-user", AffCode: "usdt7", Status: common.UserStatusEnabled, Group: "default"}).Error)
	require.NoError(t, model.DB.Create(&model.User{Id: 8, Username: "other-user", AffCode: "usdt8", Status: common.UserStatusEnabled, Group: "default"}).Error)
	// User 7 paid once before; user 8 never did.
	require.NoError(t, (&model.TopUp{UserId: 7, Amount: 10, Money: 10, TradeNo: "PAID7", PaymentMethod: "alipayglobal", PaymentProvider: model.PaymentProviderEpay, CreateTime: 1, CompleteTime: 2, Status: common.TopUpStatusSuccess}).Insert())
}

func callUSDTTopUp(t *testing.T, userID int, method string, path string, body string, handler gin.HandlerFunc, params ...gin.Param) map[string]any {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
	c.Request.RemoteAddr = "203.0.113.9:4321"
	c.Request.Header.Set("Content-Type", "application/json")
	c.Params = params
	c.Set("id", userID)
	handler(c)
	require.Equal(t, http.StatusOK, recorder.Code)
	var result map[string]any
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &result))
	return result
}

func TestRequestUSDTTopUpReturnsCheckoutAndTracksOrder(t *testing.T) {
	gateway := newFakeUSDTGateway(t)
	configureUSDTTopUpTest(t, gateway.server.URL)

	result := callUSDTTopUp(t, 7, http.MethodPost, "/api/user/usdt/order", `{"amount":500}`, RequestUSDTTopUp)
	require.Equal(t, "success", result["message"], result)
	data := result["data"].(map[string]any)
	assert.Equal(t, "TQuJpTAEmKCmcj6kJBtrnMpsM5PqKMgY25", data["address"])
	assert.Equal(t, "15.38", data["pay_amount"])
	assert.Equal(t, "TRC20", data["network"])
	assert.Equal(t, float64(1796826977), data["expires_at"])
	assert.Equal(t, "pending", data["status"])
	tradeNo := data["trade_no"].(string)

	// The gateway order is signed and carries the caller's IP and our notify URL.
	signed := map[string]string{}
	for key := range gateway.mapiForm {
		signed[key] = gateway.mapiForm.Get(key)
	}
	resigned, err := epay.GenerateParamsWithError(signed, "epay-test-key")
	require.NoError(t, err)
	assert.Equal(t, resigned["sign"], signed["sign"])
	assert.Equal(t, "usdt.trc20", signed["type"])
	assert.Equal(t, tradeNo, signed["out_trade_no"])
	assert.Equal(t, "203.0.113.9", signed["clientip"])
	assert.Equal(t, "https://api.merchant.example/api/user/epay/notify", signed["notify_url"])
	assert.Equal(t, data["money"], signed["money"])

	topUp := model.GetTopUpByTradeNo(tradeNo)
	require.NotNil(t, topUp)
	assert.Equal(t, common.TopUpStatusPending, topUp.Status)
	assert.Equal(t, model.PaymentProviderEpay, topUp.PaymentProvider)
	assert.Equal(t, int64(500), topUp.Amount)

	status := callUSDTTopUp(t, 7, http.MethodGet, "/api/user/usdt/order/"+tradeNo, "", GetUSDTTopUp, gin.Param{Key: "trade_no", Value: tradeNo})
	assert.Equal(t, "pending", status["data"].(map[string]any)["status"])

	// Another user cannot read the order.
	foreign := callUSDTTopUp(t, 8, http.MethodGet, "/api/user/usdt/order/"+tradeNo, "", GetUSDTTopUp, gin.Param{Key: "trade_no", Value: tradeNo})
	assert.Equal(t, "error", foreign["message"])
	assert.Equal(t, "Top-up order not found", foreign["data"])

	// Once the order is older than its lifetime it reads as expired.
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("trade_no = ?", tradeNo).Update("create_time", time.Now().Unix()-usdtTopUpOrderLifetime-1).Error)
	expired := callUSDTTopUp(t, 7, http.MethodGet, "/api/user/usdt/order/"+tradeNo, "", GetUSDTTopUp, gin.Param{Key: "trade_no", Value: tradeNo})
	assert.Equal(t, "expired", expired["data"].(map[string]any)["status"])
}

func TestRequestUSDTTopUpRejectsBeforeCallingGateway(t *testing.T) {
	gateway := newFakeUSDTGateway(t)
	configureUSDTTopUpTest(t, gateway.server.URL)

	belowMin := callUSDTTopUp(t, 7, http.MethodPost, "/api/user/usdt/order", `{"amount":50}`, RequestUSDTTopUp)
	assert.Equal(t, "Top-up amount cannot be less than {{min}}", belowMin["message_key"])
	assert.Equal(t, "Top-up amount cannot be less than 100", belowMin["data"])

	now := time.Now().Unix()
	for i := range usdtTopUpMaxPendingOrders {
		require.NoError(t, (&model.TopUp{UserId: 7, Amount: 100, Money: 100, TradeNo: "OPEN" + string(rune('A'+i)), PaymentMethod: usdtTopUpPaymentMethod, PaymentProvider: model.PaymentProviderEpay, CreateTime: now, Status: common.TopUpStatusPending}).Insert())
	}
	tooMany := callUSDTTopUp(t, 7, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, "Too many unpaid USDT orders (at most {{max}}). Pay them or wait for them to expire before creating a new one", tooMany["message_key"])
	assert.Equal(t, "Too many unpaid USDT orders (at most 3). Pay them or wait for them to expire before creating a new one", tooMany["data"])
	assert.Equal(t, int32(0), gateway.mapiCalls.Load())

	// Orders past their lifetime no longer count.
	require.NoError(t, model.DB.Model(&model.TopUp{}).Where("user_id = ?", 7).Update("create_time", now-usdtTopUpOrderLifetime-1).Error)
	allowed := callUSDTTopUp(t, 7, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, "success", allowed["message"], allowed)
}

func TestRequestUSDTTopUpRefusesCheckoutOutsideGatewayDomain(t *testing.T) {
	gateway := newFakeUSDTGateway(t)
	gateway.checkoutURL = "https://attacker.example/pay/checkout-counter/T1"
	configureUSDTTopUpTest(t, gateway.server.URL)

	result := callUSDTTopUp(t, 7, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, "Failed to start payment", result["data"])

	var topUps []model.TopUp
	require.NoError(t, model.DB.Where("user_id = ? AND payment_method = ?", 7, usdtTopUpPaymentMethod).Find(&topUps).Error)
	require.Len(t, topUps, 1)
	assert.Equal(t, common.TopUpStatusExpired, topUps[0].Status)
}

func TestParseUSDTCheckout(t *testing.T) {
	reordered := `<div data-expiration="1796826977"><button data-copy="7.5" type="button" id="copyAmount"></button><button data-copy="TQuJpTAEmKCmcj6kJBtrnMpsM5PqKMgY25"></button></div>`
	checkout, err := ParseUSDTCheckout(reordered)
	require.NoError(t, err)
	assert.Equal(t, USDTCheckout{Address: "TQuJpTAEmKCmcj6kJBtrnMpsM5PqKMgY25", PayAmount: "7.5", ExpiresAt: 1796826977}, *checkout)

	_, err = ParseUSDTCheckout(strings.Replace(usdtTestCheckoutPage, "TQuJpTAEmKCmcj6kJBtrnMpsM5PqKMgY25", "not-an-address", 1))
	assert.Error(t, err)
	_, err = ParseUSDTCheckout(strings.Replace(usdtTestCheckoutPage, `data-copy="15.38"`, `data-copy="0"`, 1))
	assert.Error(t, err)
}

func TestUSDTGatewayHostAllowed(t *testing.T) {
	base, _ := url.Parse("https://zf.88fk.net")
	cases := map[string]bool{
		"https://pay.88fk.net/pay/checkout-counter/1": true,
		"https://zf.88fk.net/pay/submit/1/":           true,
		"https://88fk.net/x":                          true,
		"http://pay.88fk.net/x":                       false,
		"https://pay.88fk.net.evil.example/x":         false,
		"https://evil88fk.net/x":                      false,
	}
	for raw, want := range cases {
		target, err := url.Parse(raw)
		require.NoError(t, err)
		assert.Equal(t, want, usdtGatewayHostAllowed(base, target), raw)
	}
}

func TestRequestUSDTTopUpRequiresAPaidTopUp(t *testing.T) {
	gateway := newFakeUSDTGateway(t)
	configureUSDTTopUpTest(t, gateway.server.URL)
	const message = "The USDT top-up API is available after your first successful top-up in the console"

	never := callUSDTTopUp(t, 8, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, message, never["message_key"])

	// Unpaid orders and balance-funded purchases do not count as paying.
	require.NoError(t, (&model.TopUp{UserId: 8, Amount: 100, Money: 100, TradeNo: "UNPAID8", PaymentMethod: usdtTopUpPaymentMethod, PaymentProvider: model.PaymentProviderEpay, CreateTime: 1, Status: common.TopUpStatusExpired}).Insert())
	require.NoError(t, (&model.TopUp{UserId: 8, Amount: 100, Money: 100, TradeNo: "BALANCE8", PaymentMethod: "balance", PaymentProvider: model.PaymentProviderBalance, CreateTime: 1, Status: common.TopUpStatusSuccess}).Insert())
	stillUnpaid := callUSDTTopUp(t, 8, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, message, stillUnpaid["message_key"])
	assert.Equal(t, int32(0), gateway.mapiCalls.Load())

	require.NoError(t, (&model.TopUp{UserId: 8, Amount: 10, Money: 10, TradeNo: "PAID8", PaymentMethod: "alipayglobal", PaymentProvider: model.PaymentProviderEpay, CreateTime: 1, Status: common.TopUpStatusSuccess}).Insert())
	paid := callUSDTTopUp(t, 8, http.MethodPost, "/api/user/usdt/order", `{"amount":100}`, RequestUSDTTopUp)
	assert.Equal(t, "success", paid["message"], paid)
}
