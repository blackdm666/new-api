package controller

// 88API: USDT (TRC20) top-up for programmatic clients.
//
// The browser top-up returns an epay form that the user submits to the payment
// gateway, which then jumps to the BEpusdt checkout page. Programmatic clients
// asked to stay on 88API, so this endpoint does that walk server-side: it
// creates the gateway order through mapi.php, follows the gateway jump page to
// the checkout page, and returns the receiving address and the exact USDT
// amount. Payment confirmation still arrives through the existing epay notify
// (EpayNotify -> model.RechargeEpay); nothing about crediting changes.
//
// Two checkout pages are understood. The legacy epusdt page is rendered on the
// server and carries the address and amount in its HTML. BEpusdt (v1.24+)
// serves /pay/checkout/<trade_id> with the trade id only and loads the order
// through POST /api/v1/pay/info, so that endpoint is called instead.

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Calcium-Ion/go-epay/epay"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	usdtTopUpPaymentMethod = "usdt.trc20"
	// usdtTopUpOrderLifetime matches the BEpusdt order timeout configured on
	// the gateway channel; a pending order older than this can no longer be paid.
	usdtTopUpOrderLifetime     = int64(3600)
	usdtTopUpMaxPendingOrders  = 3
	usdtTopUpMaxCheckoutHops   = 4
	usdtTopUpMaxResponseBytes  = 1 << 20
	usdtTopUpGatewayTimeout    = 25 * time.Second
	usdtTopUpCheckoutUserAgent = "Mozilla/5.0 (88API USDT top-up)"
)

var (
	usdtTopUpHTTPClient = &http.Client{
		Timeout: usdtTopUpGatewayTimeout,
		// Redirects are followed by hand so every hop is checked against the
		// gateway's domain.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	usdtJumpPattern          = regexp.MustCompile(`location\.(?:replace\(|href\s*=\s*)['"]([^'"]+)['"]`)
	usdtCheckoutAmountFirst  = regexp.MustCompile(`id="copyAmount"[^>]*?data-copy="([0-9]+(?:\.[0-9]+)?)"`)
	usdtCheckoutAmountSecond = regexp.MustCompile(`data-copy="([0-9]+(?:\.[0-9]+)?)"[^>]*?id="copyAmount"`)
	usdtCheckoutAddress      = regexp.MustCompile(`data-copy="(T[1-9A-HJ-NP-Za-km-z]{33})"`)
	usdtCheckoutExpiration   = regexp.MustCompile(`data-expiration="([0-9]{10,16})"`)
	usdtCheckoutInfoPath     = regexp.MustCompile(`^/pay/checkout/([A-Za-z0-9_-]{1,128})/?$`)
	usdtCheckoutInfoAmount   = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
	usdtTronAddress          = regexp.MustCompile(`^T[1-9A-HJ-NP-Za-km-z]{33}$`)
)

type USDTTopUpRequest struct {
	Amount int64 `json:"amount"`
}

// USDTTopUpOrder is what the client needs to pay: transfer exactly PayAmount
// USDT on Network to Address before ExpiresAt.
type USDTTopUpOrder struct {
	TradeNo      string `json:"trade_no"`
	Amount       int64  `json:"amount"`
	Money        string `json:"money"`
	Network      string `json:"network"`
	Currency     string `json:"currency"`
	Address      string `json:"address,omitempty"`
	PayAmount    string `json:"pay_amount,omitempty"`
	ExpiresAt    int64  `json:"expires_at"`
	Status       string `json:"status"`
	CreateTime   int64  `json:"create_time"`
	CompleteTime int64  `json:"complete_time,omitempty"`
}

// USDTCheckout is the payment information shown on the checkout page.
type USDTCheckout struct {
	Address   string
	PayAmount string
	ExpiresAt int64
}

// payMethodMinTopUp is the smallest top-up amount a payment method accepts:
// the site-wide minimum, raised by the method's own min_topup when it sets one.
func payMethodMinTopUp(method string) int64 {
	minAmount := getMinTopup()
	for _, payMethod := range operation_setting.PayMethods {
		if payMethod["type"] != method {
			continue
		}
		if methodMin, err := strconv.ParseInt(strings.TrimSpace(payMethod["min_topup"]), 10, 64); err == nil {
			minAmount = max(minAmount, methodMin)
		}
	}
	return minAmount
}

// RequestUSDTTopUp creates a USDT top-up order and returns the receiving
// address and the exact amount to transfer.
func RequestUSDTTopUp(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	var req USDTTopUpRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		paymentError(c, common.NewMessage("Invalid parameters"))
		return
	}
	minAmount := payMethodMinTopUp(usdtTopUpPaymentMethod)
	if req.Amount < minAmount {
		paymentError(c, common.NewMessage("Top-up amount cannot be less than {{min}}", map[string]any{"min": minAmount}))
		return
	}
	if !operation_setting.ContainsPayMethod(usdtTopUpPaymentMethod) {
		paymentError(c, common.NewMessage("Payment method does not exist"))
		return
	}
	client := GetEpayClient()
	if client == nil {
		paymentError(c, common.NewMessage("Payment information has not been configured by administrator"))
		return
	}
	id := c.GetInt("id")
	paid, err := model.HasPaidTopUp(id)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	if !paid {
		paymentError(c, common.NewMessage("The USDT top-up API is available after your first successful top-up in the console"))
		return
	}
	if rejectInvalidTopUpQuota(c, id, req.Amount) {
		return
	}
	pending, err := model.CountRecentPendingTopUps(id, usdtTopUpPaymentMethod, time.Now().Unix()-usdtTopUpOrderLifetime)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}
	if pending >= usdtTopUpMaxPendingOrders {
		paymentError(c, common.NewMessage("Too many unpaid USDT orders (at most {{max}}). Pay them or wait for them to expire before creating a new one", map[string]any{"max": usdtTopUpMaxPendingOrders}))
		return
	}
	group, err := model.GetUserGroup(id, true)
	if err != nil {
		paymentError(c, common.NewMessage("Failed to get the user group"))
		return
	}
	payMoney := getPayMoney(req.Amount, group)
	if payMoney < 0.01 {
		paymentError(c, common.NewMessage("Payment amount is too low"))
		return
	}

	tradeNo := fmt.Sprintf("USR%dNO%s%d", id, common.GetRandomString(6), time.Now().Unix())
	moneyText := strconv.FormatFloat(payMoney, 'f', 2, 64)
	ctx := c.Request.Context()
	payURL, err := createUSDTGatewayOrder(ctx, client, tradeNo, moneyText, req.Amount, c.ClientIP(), requestReturnPath(c, "/usage-logs"))
	if err != nil {
		logger.LogError(ctx, common.LogText("USDT top-up gateway order failed user_id=%d trade_no=%s amount=%d error=%q", id, tradeNo, req.Amount, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}

	amount := req.Amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		amount = decimal.NewFromInt(amount).Div(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	}
	topUp := &model.TopUp{
		UserId:          id,
		Amount:          amount,
		Money:           payMoney,
		TradeNo:         tradeNo,
		PaymentMethod:   usdtTopUpPaymentMethod,
		PaymentProvider: model.PaymentProviderEpay,
		CreateTime:      time.Now().Unix(),
		Status:          common.TopUpStatusPending,
	}
	if err := topUp.Insert(); err != nil {
		logger.LogError(ctx, common.LogText("USDT top-up failed to create order user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
		paymentError(c, common.NewMessage("Failed to create order"))
		return
	}

	checkout, err := fetchUSDTCheckout(ctx, payURL)
	if err != nil {
		// The client never saw an address, so the order cannot be paid; close
		// it so it does not count against the pending limit.
		_ = model.UpdatePendingTopUpStatus(tradeNo, model.PaymentProviderEpay, common.TopUpStatusExpired)
		logger.LogError(ctx, common.LogText("USDT top-up checkout lookup failed user_id=%d trade_no=%s error=%q", id, tradeNo, err.Error()))
		paymentError(c, common.NewMessage("Failed to start payment"))
		return
	}
	logger.LogInfo(ctx, common.LogText("USDT top-up order created user_id=%d trade_no=%s amount=%d money=%s pay_amount=%s", id, tradeNo, req.Amount, moneyText, checkout.PayAmount))

	c.JSON(http.StatusOK, gin.H{"message": "success", "data": USDTTopUpOrder{
		TradeNo:    tradeNo,
		Amount:     req.Amount,
		Money:      moneyText,
		Network:    "TRC20",
		Currency:   "USDT",
		Address:    checkout.Address,
		PayAmount:  checkout.PayAmount,
		ExpiresAt:  checkout.ExpiresAt,
		Status:     common.TopUpStatusPending,
		CreateTime: topUp.CreateTime,
	}})
}

// GetUSDTTopUp reports the state of one of the caller's USDT top-up orders.
func GetUSDTTopUp(c *gin.Context) {
	topUp := model.GetTopUpByTradeNo(c.Param("trade_no"))
	if topUp == nil || topUp.UserId != c.GetInt("id") || topUp.PaymentMethod != usdtTopUpPaymentMethod {
		paymentError(c, common.NewMessage("Top-up order not found"))
		return
	}
	status := topUp.Status
	if status == common.TopUpStatusPending && time.Now().Unix() > topUp.CreateTime+usdtTopUpOrderLifetime {
		status = common.TopUpStatusExpired
	}
	amount := topUp.Amount
	if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeTokens {
		amount = decimal.NewFromInt(amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart()
	}
	c.JSON(http.StatusOK, gin.H{"message": "success", "data": USDTTopUpOrder{
		TradeNo:      topUp.TradeNo,
		Amount:       amount,
		Money:        strconv.FormatFloat(topUp.Money, 'f', 2, 64),
		Network:      "TRC20",
		Currency:     "USDT",
		ExpiresAt:    topUp.CreateTime + usdtTopUpOrderLifetime,
		Status:       status,
		CreateTime:   topUp.CreateTime,
		CompleteTime: topUp.CompleteTime,
	}})
}

// createUSDTGatewayOrder creates the order through the gateway's server-side
// mapi.php and returns the URL that leads to the checkout page.
func createUSDTGatewayOrder(ctx context.Context, client *epay.Client, tradeNo string, money string, amount int64, clientIP string, returnURL string) (string, error) {
	if net.ParseIP(clientIP) == nil {
		return "", fmt.Errorf("invalid client ip %q", clientIP)
	}
	notifyURL, err := url.Parse(service.GetCallbackAddress() + "/api/user/epay/notify")
	if err != nil {
		return "", err
	}
	params, err := epay.GenerateParamsWithError(map[string]string{
		"pid":          client.Config.PartnerID,
		"type":         usdtTopUpPaymentMethod,
		"out_trade_no": tradeNo,
		"notify_url":   notifyURL.String(),
		"return_url":   returnURL,
		"name":         fmt.Sprintf("TUC%d", amount),
		"money":        money,
		"clientip":     clientIP,
		"device":       string(epay.PC),
		"sign_type":    "MD5",
		"sign":         "",
	}, client.Config.Key)
	if err != nil {
		return "", err
	}
	form := url.Values{}
	for key, value := range params {
		form.Set(key, value)
	}
	mapiURL := client.BaseUrl.JoinPath("mapi.php")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mapiURL.String(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := usdtTopUpHTTPClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, usdtTopUpMaxResponseBytes))
	if err != nil {
		return "", err
	}
	var result struct {
		Code    int    `json:"code"`
		Msg     string `json:"msg"`
		PayURL  string `json:"payurl"`
		PayInfo string `json:"pay_info"`
	}
	if err := common.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("gateway returned status %d with unreadable body", resp.StatusCode)
	}
	// mapi.php answers code 1 with payurl (gateway jump page); the API_INIT
	// variant answers code 0 with pay_info. Either leads to the checkout page.
	payURL := result.PayURL
	if payURL == "" && result.Code == 0 {
		payURL = result.PayInfo
	}
	if (result.Code != 1 && result.Code != 0) || payURL == "" {
		return "", fmt.Errorf("gateway rejected order code=%d msg=%q", result.Code, result.Msg)
	}
	return payURL, nil
}

// fetchUSDTCheckout follows the gateway jump pages to the checkout page and
// reads the payment information from it, or from the order info endpoint when
// the page is a BEpusdt one. Every hop must stay on the gateway's domain (for
// example zf.88fk.net -> pay.88fk.net).
func fetchUSDTCheckout(ctx context.Context, payURL string) (*USDTCheckout, error) {
	base, err := url.Parse(operation_setting.PayAddress)
	if err != nil || base.Host == "" {
		return nil, fmt.Errorf("invalid pay address")
	}
	current := payURL
	for range usdtTopUpMaxCheckoutHops {
		target, err := base.Parse(current)
		if err != nil {
			return nil, err
		}
		if !usdtGatewayHostAllowed(base, target) {
			return nil, fmt.Errorf("checkout hop leaves the gateway domain: %s", target.Host)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", usdtTopUpCheckoutUserAgent)
		resp, err := usdtTopUpHTTPClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, usdtTopUpMaxResponseBytes))
		resp.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if location := resp.Header.Get("Location"); resp.StatusCode >= 300 && resp.StatusCode < 400 && location != "" {
			next, err := target.Parse(location)
			if err != nil {
				return nil, err
			}
			current = next.String()
			continue
		}
		page := string(body)
		if checkout, err := ParseUSDTCheckout(page); err == nil {
			return checkout, nil
		}
		if trade := usdtCheckoutInfoPath.FindStringSubmatch(target.Path); trade != nil {
			// BEpusdt checkout: the page only carries the trade id, and any
			// script redirect in it is not a hop to follow.
			payload, err := common.Marshal(map[string]string{"trade_id": trade[1]})
			if err != nil {
				return nil, err
			}
			infoURL := target.ResolveReference(&url.URL{Path: "/api/v1/pay/info"})
			infoReq, err := http.NewRequestWithContext(ctx, http.MethodPost, infoURL.String(), bytes.NewReader(payload))
			if err != nil {
				return nil, err
			}
			infoReq.Header.Set("Content-Type", "application/json")
			infoReq.Header.Set("User-Agent", usdtTopUpCheckoutUserAgent)
			infoResp, err := usdtTopUpHTTPClient.Do(infoReq)
			if err != nil {
				return nil, err
			}
			infoBody, readErr := io.ReadAll(io.LimitReader(infoResp.Body, usdtTopUpMaxResponseBytes))
			infoResp.Body.Close()
			if readErr != nil {
				return nil, readErr
			}
			return ParseUSDTCheckoutInfo(infoBody, trade[1], time.Now())
		}
		match := usdtJumpPattern.FindStringSubmatch(page)
		if match == nil {
			return nil, fmt.Errorf("no checkout information at %s (status %d)", target.Path, resp.StatusCode)
		}
		next, err := target.Parse(match[1])
		if err != nil {
			return nil, err
		}
		current = next.String()
	}
	return nil, fmt.Errorf("checkout page not reached after %d hops", usdtTopUpMaxCheckoutHops)
}

func usdtGatewayHostAllowed(base *url.URL, target *url.URL) bool {
	if target.Scheme != base.Scheme {
		return false
	}
	baseHost, targetHost := base.Hostname(), target.Hostname()
	if strings.EqualFold(baseHost, targetHost) {
		return true
	}
	if net.ParseIP(baseHost) != nil {
		return false
	}
	labels := strings.Split(strings.ToLower(baseHost), ".")
	if len(labels) < 2 {
		return false
	}
	domain := strings.Join(labels[len(labels)-2:], ".")
	targetHost = strings.ToLower(targetHost)
	return targetHost == domain || strings.HasSuffix(targetHost, "."+domain)
}

// ParseUSDTCheckout reads the receiving address, exact USDT amount and expiry
// from a server-rendered (legacy epusdt) checkout page.
func ParseUSDTCheckout(page string) (*USDTCheckout, error) {
	amountMatch := usdtCheckoutAmountFirst.FindStringSubmatch(page)
	if amountMatch == nil {
		amountMatch = usdtCheckoutAmountSecond.FindStringSubmatch(page)
	}
	addressMatch := usdtCheckoutAddress.FindStringSubmatch(page)
	expirationMatch := usdtCheckoutExpiration.FindStringSubmatch(page)
	if amountMatch == nil || addressMatch == nil || expirationMatch == nil {
		return nil, fmt.Errorf("checkout page is missing amount, address or expiration")
	}
	payAmount, err := decimal.NewFromString(amountMatch[1])
	if err != nil || !payAmount.IsPositive() {
		return nil, fmt.Errorf("invalid checkout amount %q", amountMatch[1])
	}
	expiration, err := strconv.ParseInt(expirationMatch[1], 10, 64)
	if err != nil {
		return nil, err
	}
	// The page renders milliseconds; accept seconds as well.
	if expiration > 1e12 {
		expiration /= 1000
	}
	return &USDTCheckout{Address: addressMatch[1], PayAmount: amountMatch[1], ExpiresAt: expiration}, nil
}

// ParseUSDTCheckoutInfo reads the same payment information from a BEpusdt
// order info response (POST /api/v1/pay/info). Only an order that is still
// waiting for a USDT-TRC20 payment is accepted: the top-up API promises a TRC20
// address, so an order on another network must never be returned as one.
func ParseUSDTCheckoutInfo(body []byte, tradeID string, now time.Time) (*USDTCheckout, error) {
	var info struct {
		StatusCode int    `json:"status_code"`
		Message    string `json:"message"`
		Data       struct {
			TradeID   string `json:"trade_id"`
			TradeType string `json:"trade_type"`
			Address   string `json:"token"`
			// BEpusdt sends the numbers below as JSON numbers or as strings
			// depending on the field and version; both are read as text.
			Status       common.RawMessage `json:"status"`
			ActualAmount common.RawMessage `json:"actual_amount"`
			ExpiredAt    common.RawMessage `json:"expired_at"`
		} `json:"data"`
	}
	if err := common.Unmarshal(body, &info); err != nil {
		return nil, fmt.Errorf("unreadable checkout info: %w", err)
	}
	if info.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("checkout info rejected status_code=%d message=%q", info.StatusCode, info.Message)
	}
	data := info.Data
	if data.TradeID != tradeID {
		return nil, fmt.Errorf("checkout info is for another trade %q", data.TradeID)
	}
	// 1 is BEpusdt's "waiting for payment".
	if status := strings.Trim(string(data.Status), `"`); status != "1" {
		return nil, fmt.Errorf("checkout order is not waiting for payment (status %s)", status)
	}
	if data.TradeType != usdtTopUpPaymentMethod {
		return nil, fmt.Errorf("checkout order trade type is %q, want %q", data.TradeType, usdtTopUpPaymentMethod)
	}
	if !usdtTronAddress.MatchString(data.Address) {
		return nil, fmt.Errorf("invalid checkout address %q", data.Address)
	}
	amountText := strings.Trim(string(data.ActualAmount), `"`)
	payAmount, err := decimal.NewFromString(amountText)
	if err != nil || !usdtCheckoutInfoAmount.MatchString(amountText) || !payAmount.IsPositive() {
		return nil, fmt.Errorf("invalid checkout amount %q", amountText)
	}
	expiration, err := strconv.ParseInt(strings.Trim(string(data.ExpiredAt), `"`), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid checkout expiration %s", data.ExpiredAt)
	}
	if expiration > 1e12 {
		expiration /= 1000
	}
	// The gateway channel gives an order one hour; a day leaves room for a
	// longer timeout while still rejecting a value in another unit.
	if expiration <= now.Unix() || expiration > now.Add(24*time.Hour).Unix() {
		return nil, fmt.Errorf("checkout expiration %d is not within the next day", expiration)
	}
	return &USDTCheckout{Address: data.Address, PayAmount: amountText, ExpiresAt: expiration}, nil
}
