package service

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
)

// Hong Kong bills are issued in HKD. An order paid in HKD (Alipay Global
// through the payment gateway) is billed at the amount Antom actually
// charged; any other order, and one the gateway no longer keeps, is converted
// from its CNY price at the CNY→HKD rate of its payment date, and the line
// says so.
const invoiceHongKongBillCurrency = "HKD"

var (
	invoiceHongKongFXURL      = "https://api.frankfurter.dev/v2/rate/CNY/HKD"
	invoiceHongKongHTTPClient = &http.Client{Timeout: 20 * time.Second}
	invoiceHongKongGatewayURL = func() string { return strings.TrimRight(strings.TrimSpace(operation_setting.PayAddress), "/") }
)

// paymentMethodAlipayGlobal is charged in HKD by the gateway; its bill line
// must use the charged amount while the gateway still has the order, so a
// failed lookup is not papered over with a converted one.
const paymentMethodAlipayGlobal = "alipayglobal"

var invoiceCurrencyCode = regexp.MustCompile(`^[A-Z]{3}$`)
var invoiceMinorAmount = regexp.MustCompile(`^[0-9]{1,15}$`)

// invoiceHongKongBillLine is one order on a Hong Kong bill, in HKD cents.
type invoiceHongKongBillLine struct {
	Order *model.TopUp
	Cents int64
	// Note explains a converted amount; empty when the order was paid in HKD.
	Note string
}

func invoiceOrderPaidAt(order *model.TopUp) int64 {
	if order.CompleteTime != 0 {
		return order.CompleteTime
	}
	return order.CreateTime
}

func invoiceOrderCNYCents(order *model.TopUp) int64 {
	return decimal.NewFromFloat(order.Money).Shift(2).Round(0).IntPart()
}

// invoiceHongKongBillLines prices every order of a Hong Kong request in HKD.
func invoiceHongKongBillLines(ctx context.Context, orders []*model.TopUp) ([]invoiceHongKongBillLine, error) {
	rates := map[string]invoiceFXRate{}
	lines := make([]invoiceHongKongBillLine, 0, len(orders))
	for _, order := range orders {
		cny := invoiceOrderCNYCents(order)
		paid, err := invoiceGatewayPaidAmount(ctx, order)
		// The gateway deletes its orders after 14 days; such an order can only
		// be billed from our own CNY price.
		purged := errors.Is(err, errInvoiceGatewayOrderNotFound)
		if err != nil && !purged && order.PaymentMethod == paymentMethodAlipayGlobal {
			return nil, fmt.Errorf("order %s: charged HKD amount: %w", order.TradeNo, err)
		}
		if err == nil && paid.Currency == invoiceHongKongBillCurrency {
			lines = append(lines, invoiceHongKongBillLine{Order: order, Cents: paid.Minor})
			continue
		}
		if order.PaymentMethod == paymentMethodAlipayGlobal && !purged {
			return nil, fmt.Errorf("order %s: gateway reported no HKD charge", order.TradeNo)
		}
		day := time.Unix(invoiceOrderPaidAt(order), 0).In(invoiceHongKongBillLocation).Format("2006-01-02")
		rate, ok := rates[day]
		if !ok {
			rate, err = fetchInvoiceCNYHKDRate(ctx, day)
			if err != nil {
				return nil, fmt.Errorf("order %s: CNY→HKD rate of %s: %w", order.TradeNo, day, err)
			}
			rates[day] = rate
		}
		cents := decimal.NewFromInt(cny).Mul(rate.Rate).Round(0).IntPart()
		lines = append(lines, invoiceHongKongBillLine{
			Order: order,
			Cents: cents,
			Note: fmt.Sprintf("按 %s 匯率 1 CNY = %s HKD 折算自 CNY %s",
				rate.Date, rate.Rate.String(), formatInvoiceAmountCNY(cny)),
		})
	}
	return lines, nil
}

type invoicePaidAmount struct {
	Currency string
	Minor    int64
}

var (
	errInvoiceGatewayUnavailable   = errors.New("payment gateway is not configured")
	errInvoiceGatewayOrderNotFound = errors.New("payment gateway no longer has the order")
)

// invoiceGatewayOrderNotFoundMessage is how the gateway answers pay/query for
// an unknown order. Every query error shares code -1, so only the message
// tells a deleted order from a rejected request.
const invoiceGatewayOrderNotFoundMessage = "订单号不存在"

// invoiceGatewayPaidAmount asks the epay gateway what the payer was actually
// charged for an order (signed pay/query with with_pay_amount=1). Orders the
// gateway did not charge in another currency come back without an amount.
func invoiceGatewayPaidAmount(ctx context.Context, order *model.TopUp) (invoicePaidAmount, error) {
	base := invoiceHongKongGatewayURL()
	pid := strings.TrimSpace(operation_setting.EpayId)
	key := strings.TrimSpace(operation_setting.EpayKey)
	if base == "" || pid == "" || key == "" || order.TradeNo == "" {
		return invoicePaidAmount{}, errInvoiceGatewayUnavailable
	}
	if order.PaymentProvider != "" && order.PaymentProvider != model.PaymentProviderEpay {
		return invoicePaidAmount{}, errInvoiceGatewayUnavailable
	}
	params := map[string]string{
		"pid":             pid,
		"out_trade_no":    order.TradeNo,
		"timestamp":       strconv.FormatInt(time.Now().Unix(), 10),
		"with_pay_amount": "1",
	}
	params["sign"] = invoiceEpaySign(params, key)
	params["sign_type"] = "MD5"
	form := url.Values{}
	for name, value := range params {
		form.Set(name, value)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api.php?s=pay/query", strings.NewReader(form.Encode()))
	if err != nil {
		return invoicePaidAmount{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := invoiceHongKongHTTPClient.Do(req)
	if err != nil {
		return invoicePaidAmount{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return invoicePaidAmount{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return invoicePaidAmount{}, fmt.Errorf("gateway HTTP %d", resp.StatusCode)
	}
	var result struct {
		Code           json.Number `json:"code"`
		Msg            string      `json:"msg"`
		Status         json.Number `json:"status"`
		PayCurrency    string      `json:"pay_currency"`
		PayAmountMinor string      `json:"pay_amount_minor"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return invoicePaidAmount{}, fmt.Errorf("gateway reply: %w", err)
	}
	if result.Code.String() == "-1" && strings.TrimSpace(result.Msg) == invoiceGatewayOrderNotFoundMessage {
		return invoicePaidAmount{}, errInvoiceGatewayOrderNotFound
	}
	if result.Code.String() != "0" {
		return invoicePaidAmount{}, fmt.Errorf("gateway code %s: %s", result.Code.String(), result.Msg)
	}
	if result.Status.String() != "1" {
		return invoicePaidAmount{}, errors.New("gateway order is not paid")
	}
	if result.PayCurrency == "" {
		return invoicePaidAmount{}, nil
	}
	if !invoiceCurrencyCode.MatchString(result.PayCurrency) || !invoiceMinorAmount.MatchString(result.PayAmountMinor) {
		return invoicePaidAmount{}, fmt.Errorf("gateway amount %q %q", result.PayCurrency, result.PayAmountMinor)
	}
	minor, _ := strconv.ParseInt(result.PayAmountMinor, 10, 64)
	if minor <= 0 {
		return invoicePaidAmount{}, errors.New("gateway amount is zero")
	}
	return invoicePaidAmount{Currency: result.PayCurrency, Minor: minor}, nil
}

// invoiceEpaySign is the epay MD5 signature: sorted non-empty fields joined
// as k=v&… with the merchant key appended.
func invoiceEpaySign(params map[string]string, key string) string {
	names := make([]string, 0, len(params))
	for name, value := range params {
		if name == "sign" || name == "sign_type" || value == "" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for index, name := range names {
		parts[index] = name + "=" + params[name]
	}
	sum := md5.Sum([]byte(strings.Join(parts, "&") + key))
	return hex.EncodeToString(sum[:])
}

type invoiceFXRate struct {
	Date string
	Rate decimal.Decimal
}

// fetchInvoiceCNYHKDRate reads the CNY→HKD reference rate of a day (the
// last published one on or before it), from the same source the gateway
// uses to price Alipay Global orders.
func fetchInvoiceCNYHKDRate(ctx context.Context, day string) (invoiceFXRate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, invoiceHongKongFXURL+"?date="+url.QueryEscape(day), nil)
	if err != nil {
		return invoiceFXRate{}, err
	}
	resp, err := invoiceHongKongHTTPClient.Do(req)
	if err != nil {
		return invoiceFXRate{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return invoiceFXRate{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return invoiceFXRate{}, fmt.Errorf("rate HTTP %d", resp.StatusCode)
	}
	var result struct {
		Date  string      `json:"date"`
		Base  string      `json:"base"`
		Quote string      `json:"quote"`
		Rate  json.Number `json:"rate"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return invoiceFXRate{}, fmt.Errorf("rate reply: %w", err)
	}
	rate, err := decimal.NewFromString(result.Rate.String())
	if err != nil || result.Base != "CNY" || result.Quote != "HKD" {
		return invoiceFXRate{}, fmt.Errorf("rate reply %s", strings.TrimSpace(string(body)))
	}
	if rate.LessThan(decimal.NewFromFloat(0.8)) || rate.GreaterThan(decimal.NewFromFloat(1.5)) {
		return invoiceFXRate{}, fmt.Errorf("rate %s out of range", rate.String())
	}
	if _, err := time.Parse("2006-01-02", result.Date); err != nil {
		result.Date = day
	}
	return invoiceFXRate{Date: result.Date, Rate: rate}, nil
}
