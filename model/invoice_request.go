package model

import (
	"errors"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	InvoiceStatusPending   = 1
	InvoiceStatusIssued    = 2
	InvoiceStatusRejected  = 3
	InvoiceStatusWithdrawn = 4
	InvoiceStatusExpired   = 5

	// 88api: mainland requests are ordinary VAT e-invoices; Hong Kong
	// requests are billed as an INVOICE (帳單) with only the recipient name
	// and no tax fee.
	InvoiceRegionMainland = "mainland"
	InvoiceRegionHongKong = "hk"

	InvoiceCompanyNameMaxLength    = 255
	InvoiceTaxNumberMaxLength      = 64
	InvoiceBankNameMaxLength       = 255
	InvoiceBankAccountMaxLength    = 128
	InvoiceCompanyAddressMaxLength = 512
	InvoiceCompanyPhoneMaxLength   = 32
	InvoiceEmailMaxLength          = 128
	InvoiceRemarkMaxLength         = 2000
)

var (
	ErrInvoiceRequestNotFound         = errors.New("invoice request not found")
	ErrInvoiceRequestForbidden        = errors.New("invoice request forbidden")
	ErrInvoiceStatusInvalid           = errors.New("invoice status invalid")
	ErrInvoiceStatusTransition        = errors.New("invoice status transition is not allowed")
	ErrInvoiceRejectionReasonRequired = errors.New("invoice rejection reason is required")
	ErrInvoiceRejectionReasonInvalid  = errors.New("invoice rejection reason is invalid")
	ErrInvoiceOrderEmpty              = errors.New("invoice order empty")
	ErrInvoiceOrderInvalid            = errors.New("invoice order invalid")
	ErrInvoiceOrderDuplicate          = errors.New("invoice order duplicate")
	ErrInvoiceAmountTooSmall          = errors.New("invoice amount too small")
	ErrInvoiceTaxFeeInsufficient      = errors.New("invoice tax fee balance insufficient")
	ErrInvoiceCompanyEmpty            = errors.New("invoice company empty")
	ErrInvoiceCompanyInvalid          = errors.New("invoice company invalid")
	ErrInvoiceTaxNumberEmpty          = errors.New("invoice tax number empty")
	ErrInvoiceTaxNumberInvalid        = errors.New("invoice tax number invalid")
	ErrInvoiceEmailEmpty              = errors.New("invoice email empty")
	ErrInvoiceEmailInvalid            = errors.New("invoice email invalid")
	ErrInvoiceOptionalFieldInvalid    = errors.New("invoice optional field invalid")
	ErrInvoiceWithdrawForbidden       = errors.New("invoice withdrawal is not allowed")
	ErrInvoicePurgeForbidden          = errors.New("invoice purge is not allowed")
	ErrInvoiceFileRequired            = errors.New("invoice file required")
	ErrInvoiceRegionInvalid           = errors.New("invoice region invalid")
)

type InvoiceTaxFeeInsufficientError struct {
	FeeCents       int64
	AvailableCents int64
}

func (err *InvoiceTaxFeeInsufficientError) Error() string {
	return ErrInvoiceTaxFeeInsufficient.Error()
}

func (err *InvoiceTaxFeeInsufficientError) Unwrap() error {
	return ErrInvoiceTaxFeeInsufficient
}

type InvoiceRequest struct {
	Id                 int     `json:"id"`
	UserId             int     `json:"user_id" gorm:"index;not null"`
	Username           string  `json:"username" gorm:"type:varchar(64);index"`
	Region             string  `json:"region" gorm:"type:varchar(16);not null;default:'mainland'"`
	CompanyName        string  `json:"company_name" gorm:"type:varchar(255);not null"`
	TaxNumber          string  `json:"tax_number" gorm:"type:varchar(64);not null;index"`
	BankName           string  `json:"bank_name" gorm:"type:varchar(255)"`
	BankAccount        string  `json:"bank_account" gorm:"type:varchar(128)"`
	CompanyAddress     string  `json:"company_address" gorm:"type:varchar(512)"`
	CompanyPhone       string  `json:"company_phone" gorm:"type:varchar(32)"`
	Email              string  `json:"-" gorm:"type:varchar(128);not null"`
	Remark             string  `json:"remark" gorm:"type:text"`
	TopUpOrderIds      string  `json:"topup_order_ids" gorm:"type:text;not null"`
	OrderNumbers       string  `json:"-" gorm:"type:text"`
	TotalMoney         float64 `json:"total_money"`
	TotalMoneyCents    int64   `json:"total_money_cents" gorm:"bigint;default:0"`
	TaxRateBasisPoints int     `json:"tax_rate_basis_points" gorm:"default:0"`
	TaxFeeCents        int64   `json:"tax_fee_cents" gorm:"bigint;default:0"`
	TaxFeeQuota        int     `json:"tax_fee_quota" gorm:"default:0"`
	// TaxFeeRefundedTime is set when the request leaves the pending state
	// without an invoice and TaxFeeQuota was credited back to the wallet.
	TaxFeeRefundedTime int64  `json:"tax_fee_refunded_time" gorm:"bigint;default:0"`
	Status             int    `json:"status" gorm:"type:int;index;default:1"`
	RejectionReason    string `json:"rejection_reason" gorm:"type:varchar(500)"`
	IssuedTime         int64  `json:"issued_time" gorm:"bigint;default:0"`
	RedactedTime       int64  `json:"redacted_time" gorm:"bigint;index;default:0"`
	ExpiryWarningTime  int64  `json:"expiry_warning_time" gorm:"bigint;index;default:0"`
	ExpiresAt          int64  `json:"expires_at" gorm:"-"`
	CreatedTime        int64  `json:"created_time" gorm:"bigint;index"`
	UpdatedTime        int64  `json:"updated_time" gorm:"bigint;index"`
}

type InvoiceOrderClaim struct {
	TopUpId          int   `json:"topup_id" gorm:"primaryKey;autoIncrement:false"`
	InvoiceRequestId int   `json:"invoice_request_id" gorm:"index;not null"`
	UserId           int   `json:"user_id" gorm:"index;not null"`
	CreatedTime      int64 `json:"created_time" gorm:"bigint"`
}

type InvoiceRequestEvent struct {
	Id               int    `json:"id"`
	InvoiceRequestId int    `json:"invoice_request_id" gorm:"index;not null"`
	FromStatus       int    `json:"from_status" gorm:"type:int;not null"`
	ToStatus         int    `json:"to_status" gorm:"type:int;not null"`
	OperatorId       int    `json:"operator_id" gorm:"index;not null"`
	Reason           string `json:"reason" gorm:"type:varchar(500)"`
	CreatedTime      int64  `json:"created_time" gorm:"bigint;index"`
	// OperatorName is the operator's username, resolved when events are listed.
	OperatorName string `json:"operator_name" gorm:"-"`
}

const (
	invoiceSearchKindUsername = "username"
	invoiceSearchKindCompany  = "company"
	invoiceSearchKindTax      = "tax"
	invoiceSearchKindOrder    = "order"
)

// InvoiceSearchTerm keeps the administrator search path independent from the
// invoice payload. Values are normalized once and prefix-matched through an
// index instead of scanning multiple invoice columns with %keyword%.
type InvoiceSearchTerm struct {
	Id               int    `json:"id"`
	InvoiceRequestId int    `json:"invoice_request_id" gorm:"not null;index;uniqueIndex:idx_invoice_search_term"`
	Kind             string `json:"kind" gorm:"type:varchar(16);not null;uniqueIndex:idx_invoice_search_term"`
	Value            string `json:"value" gorm:"type:varchar(255);not null;index;uniqueIndex:idx_invoice_search_term"`
}

type InvoiceRequestQueryOptions struct {
	UserId             int
	Status             int
	Keyword            string
	PrioritizeExpiring bool
}

type CreateInvoiceRequestParams struct {
	UserId         int
	Username       string
	Region         string
	CompanyName    string
	TaxNumber      string
	BankName       string
	BankAccount    string
	CompanyAddress string
	CompanyPhone   string
	Email          string
	Remark         string
	TopUpOrderIds  []int
	// SaveTitle also keeps the billing details as one of the user's saved
	// invoice titles.
	SaveTitle bool
}

type InvoiceNotificationFactory func(request *InvoiceRequest) ([]*InvoiceNotificationDelivery, error)

// InvoiceUserNotificationFactory builds notifications addressed to the
// applicant. The account is read inside the same transaction as the status
// change, so background jobs need no extra lookup outside it.
type InvoiceUserNotificationFactory func(request *InvoiceRequest, user *User) ([]*InvoiceNotificationDelivery, error)

func CalculateInvoiceTaxFee(totalCents int64, rateBasisPoints int) (int64, int, error) {
	if totalCents < 0 || rateBasisPoints < 0 || rateBasisPoints > 10000 {
		return 0, 0, errors.New("invalid invoice tax fee input")
	}
	feeCents := decimal.NewFromInt(totalCents).
		Mul(decimal.NewFromInt(int64(rateBasisPoints))).
		Div(decimal.NewFromInt(10000)).
		Round(0).
		IntPart()
	if feeCents == 0 {
		return 0, 0, nil
	}
	if common.QuotaPerUnit <= 0 || operation_setting.USDExchangeRate <= 0 {
		return 0, 0, errors.New("invoice tax fee quota conversion is not configured")
	}
	feeCNY := decimal.NewFromInt(feeCents).Div(decimal.NewFromInt(100))
	feeQuota, err := common.WalletQuotaFromDecimalStrict(
		feeCNY.
			Div(decimal.NewFromFloat(operation_setting.USDExchangeRate)).
			Mul(decimal.NewFromFloat(common.QuotaPerUnit)),
	)
	if err != nil {
		return 0, 0, err
	}
	return feeCents, feeQuota, nil
}

func InvoiceQuotaToCNYCents(quota int) int64 {
	if quota <= 0 || common.QuotaPerUnit <= 0 || operation_setting.USDExchangeRate <= 0 {
		return 0
	}
	return decimal.NewFromInt(int64(quota)).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Mul(decimal.NewFromFloat(operation_setting.USDExchangeRate)).
		Mul(decimal.NewFromInt(100)).
		Round(0).
		IntPart()
}

func (request *InvoiceRequest) BeforeCreate(tx *gorm.DB) error {
	now := common.GetTimestamp()
	if request.CreatedTime == 0 {
		request.CreatedTime = now
	}
	if request.UpdatedTime == 0 {
		request.UpdatedTime = now
	}
	return nil
}

func IsValidInvoiceStatus(status int) bool {
	switch status {
	case InvoiceStatusPending, InvoiceStatusIssued, InvoiceStatusRejected, InvoiceStatusWithdrawn, InvoiceStatusExpired:
		return true
	default:
		return false
	}
}

func normalizeInvoiceOrderIDs(orderIds []int) ([]int, error) {
	if len(orderIds) == 0 {
		return nil, ErrInvoiceOrderEmpty
	}
	if len(orderIds) > 100 {
		return nil, ErrInvoiceOrderInvalid
	}
	seen := make(map[int]struct{}, len(orderIds))
	normalized := make([]int, 0, len(orderIds))
	for _, orderId := range orderIds {
		if orderId <= 0 {
			return nil, ErrInvoiceOrderInvalid
		}
		if _, exists := seen[orderId]; exists {
			continue
		}
		seen[orderId] = struct{}{}
		normalized = append(normalized, orderId)
	}
	return normalized, nil
}

func (request *InvoiceRequest) SetTopUpOrderIDs(orderIds []int) error {
	normalized, err := normalizeInvoiceOrderIDs(orderIds)
	if err != nil {
		return err
	}
	raw, err := common.Marshal(normalized)
	if err != nil {
		return err
	}
	request.TopUpOrderIds = string(raw)
	return nil
}

func (request *InvoiceRequest) GetTopUpOrderIDs() ([]int, error) {
	if strings.TrimSpace(request.TopUpOrderIds) == "" {
		return []int{}, nil
	}
	var orderIds []int
	if err := common.UnmarshalJsonStr(request.TopUpOrderIds, &orderIds); err != nil {
		return nil, err
	}
	return normalizeInvoiceOrderIDs(orderIds)
}

func fetchInvoiceOrders(tx *gorm.DB, userId int, orderIds []int) ([]*TopUp, error) {
	var orders []*TopUp
	err := tx.Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess).
		Where("id IN ?", orderIds).
		Find(&orders).Error
	return orders, err
}

// invoiceableTopUps keeps only top-ups paid in CNY, the only currency invoices
// are issued in. Orders from CNY-only gateways and orders created before the
// currency column existed have no currency recorded and stay eligible.
func invoiceableTopUps(db *gorm.DB) *gorm.DB {
	return db.Where("(currency IS NULL OR TRIM(currency) = '' OR UPPER(TRIM(currency)) = ?)", "CNY")
}

func orderInvoiceTopUps(orderIds []int, orders []*TopUp) []*TopUp {
	orderIndex := make(map[int]*TopUp, len(orders))
	for _, order := range orders {
		orderIndex[order.Id] = order
	}
	result := make([]*TopUp, 0, len(orderIds))
	for _, orderId := range orderIds {
		if order := orderIndex[orderId]; order != nil {
			result = append(result, order)
		}
	}
	return result
}

func invoiceOrderNumbers(orders []*TopUp) string {
	values := make([]string, 0, len(orders))
	for _, order := range orders {
		if tradeNo := strings.TrimSpace(order.TradeNo); tradeNo != "" {
			values = append(values, tradeNo)
		}
	}
	return strings.Join(values, "\n")
}

func normalizedInvoiceSearchValue(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func buildInvoiceSearchTerms(request *InvoiceRequest, orders []*TopUp) []*InvoiceSearchTerm {
	values := []struct {
		kind  string
		value string
	}{
		{kind: invoiceSearchKindUsername, value: request.Username},
		{kind: invoiceSearchKindCompany, value: request.CompanyName},
		{kind: invoiceSearchKindTax, value: request.TaxNumber},
	}
	for _, order := range orders {
		values = append(values, struct {
			kind  string
			value string
		}{kind: invoiceSearchKindOrder, value: order.TradeNo})
	}

	terms := make([]*InvoiceSearchTerm, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, item := range values {
		value := normalizedInvoiceSearchValue(item.value)
		if value == "" || len([]rune(value)) > 255 {
			continue
		}
		key := item.kind + "\x00" + value
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		terms = append(terms, &InvoiceSearchTerm{
			InvoiceRequestId: request.Id,
			Kind:             item.kind,
			Value:            value,
		})
	}
	return terms
}

func createInvoiceSearchTerms(tx *gorm.DB, request *InvoiceRequest, orders []*TopUp) error {
	terms := buildInvoiceSearchTerms(request, orders)
	if len(terms) == 0 {
		return nil
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&terms).Error
}

// BackfillInvoiceSearchTerms upgrades existing non-redacted invoice requests.
// It is safe to rerun: only requests without search terms are selected and the
// unique key makes retries idempotent.
func BackfillInvoiceSearchTerms(batchSize int) (int, error) {
	if batchSize <= 0 || batchSize > 500 {
		batchSize = 100
	}
	backfilled := 0
	lastID := 0
	for {
		var requests []*InvoiceRequest
		err := DB.Where("id > ? AND redacted_time = 0 AND NOT EXISTS (SELECT 1 FROM invoice_search_terms WHERE invoice_search_terms.invoice_request_id = invoice_requests.id)", lastID).
			Order("id ASC").Limit(batchSize).Find(&requests).Error
		if err != nil {
			return backfilled, err
		}
		if len(requests) == 0 {
			return backfilled, nil
		}
		for _, request := range requests {
			lastID = request.Id
			orderIds, parseErr := request.GetTopUpOrderIDs()
			if parseErr != nil {
				common.SysLog("invoice search backfill skipped malformed order IDs for request " + strconv.Itoa(request.Id))
				orderIds = nil
			}
			orders, fetchErr := fetchInvoiceOrders(DB, request.UserId, orderIds)
			if fetchErr != nil {
				return backfilled, fetchErr
			}
			if err := createInvoiceSearchTerms(DB, request, orders); err != nil {
				return backfilled, err
			}
			backfilled++
		}
	}
}

func escapeInvoiceSearchPrefix(value string) string {
	replacer := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	return replacer.Replace(value) + "%"
}

func createIndependentInvoiceOrderClaims(tx *gorm.DB, request *InvoiceRequest, orderIds []int) error {
	claims := make([]*InvoiceOrderClaim, 0, len(orderIds))
	now := common.GetTimestamp()
	for _, orderId := range orderIds {
		claims = append(claims, &InvoiceOrderClaim{
			TopUpId:          orderId,
			InvoiceRequestId: request.Id,
			UserId:           request.UserId,
			CreatedTime:      now,
		})
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claims)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(claims)) {
		return ErrInvoiceOrderDuplicate
	}
	return nil
}

func CreateInvoiceRequest(params CreateInvoiceRequestParams) (*InvoiceRequest, []*TopUp, error) {
	return CreateInvoiceRequestWithNotifications(params, nil)
}

func CreateInvoiceRequestWithNotifications(params CreateInvoiceRequestParams, notificationFactory InvoiceNotificationFactory) (*InvoiceRequest, []*TopUp, error) {
	details, err := InvoiceTitleDetails{
		Region:         params.Region,
		CompanyName:    params.CompanyName,
		TaxNumber:      params.TaxNumber,
		BankName:       params.BankName,
		BankAccount:    params.BankAccount,
		CompanyAddress: params.CompanyAddress,
		CompanyPhone:   params.CompanyPhone,
	}.Normalize()
	if err != nil {
		return nil, nil, err
	}
	email := strings.TrimSpace(params.Email)
	parsedEmail, parseErr := mail.ParseAddress(email)
	if email == "" {
		return nil, nil, ErrInvoiceEmailEmpty
	}
	if parseErr != nil || !strings.EqualFold(parsedEmail.Address, email) || len([]rune(email)) > InvoiceEmailMaxLength {
		return nil, nil, ErrInvoiceEmailInvalid
	}
	if len([]rune(strings.TrimSpace(params.Remark))) > InvoiceRemarkMaxLength {
		return nil, nil, ErrInvoiceOptionalFieldInvalid
	}
	orderIds, err := normalizeInvoiceOrderIDs(params.TopUpOrderIds)
	if err != nil {
		return nil, nil, err
	}

	var request *InvoiceRequest
	var orderedTopUps []*TopUp
	err = DB.Transaction(func(tx *gorm.DB) error {
		orders, err := fetchInvoiceOrders(tx.Scopes(invoiceableTopUps), params.UserId, orderIds)
		if err != nil {
			return err
		}
		if len(orders) != len(orderIds) {
			return ErrInvoiceOrderInvalid
		}
		orderedTopUps = orderInvoiceTopUps(orderIds, orders)
		total := decimal.Zero
		for _, order := range orderedTopUps {
			total = total.Add(decimal.NewFromFloat(order.Money))
		}
		totalCents := total.Mul(decimal.NewFromInt(100)).Round(0).IntPart()
		if totalCents < setting.InvoiceMinimumAmountCents {
			return ErrInvoiceAmountTooSmall
		}
		taxRateBasisPoints := setting.InvoiceTaxRateBasisPoints
		if details.Region == InvoiceRegionHongKong {
			taxRateBasisPoints = 0
		}
		taxFeeCents, taxFeeQuota, err := CalculateInvoiceTaxFee(totalCents, taxRateBasisPoints)
		if err != nil {
			return err
		}
		if taxFeeQuota > 0 {
			var user User
			if err := lockForUpdate(tx).Select("id", "quota").First(&user, params.UserId).Error; err != nil {
				return err
			}
			if user.Quota < taxFeeQuota {
				return &InvoiceTaxFeeInsufficientError{
					FeeCents:       taxFeeCents,
					AvailableCents: InvoiceQuotaToCNYCents(user.Quota),
				}
			}
			result := tx.Model(&User{}).
				Where("id = ? AND quota >= ?", params.UserId, taxFeeQuota).
				Update("quota", gorm.Expr("quota - ?", taxFeeQuota))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return &InvoiceTaxFeeInsufficientError{
					FeeCents:       taxFeeCents,
					AvailableCents: InvoiceQuotaToCNYCents(user.Quota),
				}
			}
		}

		now := common.GetTimestamp()
		request = &InvoiceRequest{
			UserId:             params.UserId,
			Username:           strings.TrimSpace(params.Username),
			Region:             details.Region,
			CompanyName:        details.CompanyName,
			TaxNumber:          details.TaxNumber,
			BankName:           details.BankName,
			BankAccount:        details.BankAccount,
			CompanyAddress:     details.CompanyAddress,
			CompanyPhone:       details.CompanyPhone,
			Email:              email,
			Remark:             strings.TrimSpace(params.Remark),
			OrderNumbers:       invoiceOrderNumbers(orderedTopUps),
			TotalMoney:         decimal.NewFromInt(totalCents).Div(decimal.NewFromInt(100)).InexactFloat64(),
			TotalMoneyCents:    totalCents,
			TaxRateBasisPoints: taxRateBasisPoints,
			TaxFeeCents:        taxFeeCents,
			TaxFeeQuota:        taxFeeQuota,
			Status:             InvoiceStatusPending,
			CreatedTime:        now,
			UpdatedTime:        now,
		}
		if err := request.SetTopUpOrderIDs(orderIds); err != nil {
			return err
		}
		if err := tx.Create(request).Error; err != nil {
			return err
		}
		if err := createIndependentInvoiceOrderClaims(tx, request, orderIds); err != nil {
			return err
		}
		if err := createInvoiceSearchTerms(tx, request, orderedTopUps); err != nil {
			return err
		}
		if params.SaveTitle {
			if err := rememberInvoiceTitleTx(tx, params.UserId, details); err != nil {
				return err
			}
		}
		if err := tx.Create(&InvoiceRequestEvent{
			InvoiceRequestId: request.Id,
			FromStatus:       0,
			ToStatus:         InvoiceStatusPending,
			OperatorId:       params.UserId,
			CreatedTime:      now,
		}).Error; err != nil {
			return err
		}
		if notificationFactory != nil {
			deliveries, err := notificationFactory(request)
			if err != nil {
				return err
			}
			for _, delivery := range deliveries {
				if _, _, err := EnqueueInvoiceNotificationTx(tx, delivery); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if request.TaxFeeQuota > 0 {
		if err := cacheDecrUserQuota(request.UserId, int64(request.TaxFeeQuota)); err != nil {
			common.SysLog(fmt.Sprintf("failed to sync invoice tax fee debit to user quota cache: %v", err))
			_ = invalidateUserCache(request.UserId)
		}
		RecordLog(request.UserId, LogTypeSystem, common.NewMessage(fmt.Sprintf(
			"发票申请税费扣款：申请 #%d，开票金额 ¥%.2f，税率 %.2f%%，税费 ¥%.2f",
			request.Id,
			request.TotalMoney,
			float64(request.TaxRateBasisPoints)/100,
			float64(request.TaxFeeCents)/100,
		)))
	}
	return request, orderedTopUps, nil
}

func ListInvoiceRequests(options InvoiceRequestQueryOptions, pageInfo *common.PageInfo) ([]*InvoiceRequest, int64, error) {
	query := DB.Model(&InvoiceRequest{})
	if options.UserId > 0 {
		query = query.Where("user_id = ?", options.UserId)
	}
	if options.Status > 0 {
		query = query.Where("status = ?", options.Status)
	}
	if keyword := strings.TrimSpace(options.Keyword); keyword != "" {
		normalizedKeyword := normalizedInvoiceSearchValue(keyword)
		conditions := "EXISTS (SELECT 1 FROM invoice_search_terms WHERE invoice_search_terms.invoice_request_id = invoice_requests.id AND invoice_search_terms.value LIKE ? ESCAPE '!')"
		args := []interface{}{escapeInvoiceSearchPrefix(normalizedKeyword)}
		if id, err := strconv.Atoi(keyword); err == nil && id > 0 {
			conditions = "id = ? OR " + conditions
			args = append([]interface{}{id}, args...)
		}
		query = query.Where("("+conditions+")", args...)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var requests []*InvoiceRequest
	order := "updated_time DESC, id DESC"
	if options.PrioritizeExpiring {
		// Pending requests that already got an expiry warning stay pinned at the
		// top, oldest first; every other request follows, most recently updated first.
		order = "CASE WHEN status = 1 AND expiry_warning_time > 0 THEN 0 ELSE 1 END ASC, CASE WHEN status = 1 AND expiry_warning_time > 0 THEN created_time ELSE 0 END ASC, updated_time DESC, id DESC"
	}
	err := query.Order(order).
		Limit(pageInfo.GetPageSize()).
		Offset(pageInfo.GetStartIdx()).
		Find(&requests).Error
	enrichInvoiceRequestExpiry(requests)
	return requests, total, err
}

func enrichInvoiceRequestExpiry(requests []*InvoiceRequest) {
	if setting.InvoicePendingExpiryDays <= 0 {
		return
	}
	ttl := int64(setting.InvoicePendingExpiryDays) * 24 * 3600
	for _, request := range requests {
		if request != nil && request.Status == InvoiceStatusPending && request.CreatedTime > 0 {
			request.ExpiresAt = request.CreatedTime + ttl
		}
	}
}

// ListPendingInvoiceRequests returns every pending request that still holds
// its applicant details, oldest first.
func ListPendingInvoiceRequests() ([]*InvoiceRequest, error) {
	var requests []*InvoiceRequest
	err := DB.Where("status = ? AND redacted_time = ?", InvoiceStatusPending, 0).Order("id ASC").Find(&requests).Error
	return requests, err
}

func GetInvoiceRequestById(id int) (*InvoiceRequest, error) {
	var request InvoiceRequest
	if err := DB.First(&request, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvoiceRequestNotFound
		}
		return nil, err
	}
	return &request, nil
}

func GetUserInvoiceRequestById(id int, userId int) (*InvoiceRequest, error) {
	request, err := GetInvoiceRequestById(id)
	if err != nil {
		return nil, err
	}
	if request.UserId != userId {
		return nil, ErrInvoiceRequestForbidden
	}
	return request, nil
}

func GetInvoiceRequestOrders(request *InvoiceRequest) ([]*TopUp, error) {
	orderIds, err := request.GetTopUpOrderIDs()
	if err != nil {
		return nil, err
	}
	orders, err := fetchInvoiceOrders(DB, request.UserId, orderIds)
	if err != nil {
		return nil, err
	}
	return orderInvoiceTopUps(orderIds, orders), nil
}

func ListEligibleInvoiceOrders(userId int) ([]*TopUp, error) {
	var claimedIds []int
	if err := DB.Model(&InvoiceOrderClaim{}).Where("user_id = ?", userId).Pluck("top_up_id", &claimedIds).Error; err != nil {
		return nil, err
	}
	query := DB.Scopes(invoiceableTopUps).Where("user_id = ? AND status = ?", userId, common.TopUpStatusSuccess)
	if len(claimedIds) > 0 {
		query = query.Not("id IN ?", claimedIds)
	}
	var orders []*TopUp
	err := query.Order("complete_time DESC, id DESC").Find(&orders).Error
	return orders, err
}

func UpdateInvoiceRequestStatus(id int, status int, operatorId int, reason string) (*InvoiceRequest, error) {
	return UpdateInvoiceRequestStatusWithNotifications(id, status, operatorId, reason, nil)
}

func UpdateInvoiceRequestStatusWithNotifications(id int, status int, operatorId int, reason string, notificationFactory InvoiceNotificationFactory) (*InvoiceRequest, error) {
	if !IsValidInvoiceStatus(status) {
		return nil, ErrInvoiceStatusInvalid
	}
	reason = strings.TrimSpace(reason)
	if status == InvoiceStatusRejected {
		if reason == "" {
			return nil, ErrInvoiceRejectionReasonRequired
		}
		if len([]rune(reason)) > 500 {
			return nil, ErrInvoiceRejectionReasonInvalid
		}
	}
	var request InvoiceRequest
	refundedQuota := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		refundedQuota = 0
		if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvoiceRequestNotFound
			}
			return err
		}
		if request.Status == status {
			return nil
		}
		if request.Status != InvoiceStatusPending || (status != InvoiceStatusIssued && status != InvoiceStatusRejected) {
			return ErrInvoiceStatusTransition
		}
		if status == InvoiceStatusRejected {
			refunded, err := closePendingInvoiceRequestTx(tx, &request, InvoiceStatusRejected, operatorId, reason)
			if err != nil {
				return err
			}
			refundedQuota = refunded
		} else {
			var fileCount int64
			if err := tx.Model(&InvoiceFile{}).Where("invoice_request_id = ?", request.Id).Count(&fileCount).Error; err != nil {
				return err
			}
			if fileCount == 0 {
				return ErrInvoiceFileRequired
			}
			now := common.GetTimestamp()
			result := tx.Model(&InvoiceRequest{}).
				Where("id = ? AND status = ?", request.Id, InvoiceStatusPending).
				Updates(map[string]any{
					"status":           status,
					"updated_time":     now,
					"issued_time":      now,
					"rejection_reason": "",
				})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return ErrInvoiceStatusTransition
			}
			if err := tx.Create(&InvoiceRequestEvent{
				InvoiceRequestId: request.Id,
				FromStatus:       request.Status,
				ToStatus:         status,
				OperatorId:       operatorId,
				Reason:           reason,
				CreatedTime:      now,
			}).Error; err != nil {
				return err
			}
			request.Status = status
			request.RejectionReason = ""
			request.UpdatedTime = now
			request.IssuedTime = now
		}
		if notificationFactory != nil {
			deliveries, err := notificationFactory(&request)
			if err != nil {
				return err
			}
			for _, delivery := range deliveries {
				if _, _, err := EnqueueInvoiceNotificationTx(tx, delivery); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	recordInvoiceTaxFeeRefund(&request, refundedQuota)
	enrichInvoiceRequestExpiry([]*InvoiceRequest{&request})
	return &request, nil
}

func queueAndDeleteInvoiceFilesTx(tx *gorm.DB, requestId int) error {
	var files []*InvoiceFile
	if err := tx.Where("invoice_request_id = ?", requestId).Find(&files).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	for _, file := range files {
		cleanup := &InvoiceFileCleanup{
			StorageProfileId: file.StorageProfileId,
			StorageType:      file.StorageType,
			StorageKey:       file.StorageKey,
			NextAttemptTime:  now,
			CreatedTime:      now,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(cleanup).Error; err != nil {
			return err
		}
	}
	return tx.Where("invoice_request_id = ?", requestId).Delete(&InvoiceFile{}).Error
}

func queueAndDeleteInvoiceUploadsTx(tx *gorm.DB, requestId int) error {
	var uploads []*InvoiceFileUpload
	if err := tx.Where("invoice_request_id = ?", requestId).Find(&uploads).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	for _, upload := range uploads {
		cleanup := &InvoiceFileCleanup{
			StorageProfileId: upload.StorageProfileId,
			StorageType:      upload.StorageType,
			StorageKey:       upload.StorageKey,
			NextAttemptTime:  now,
			CreatedTime:      now,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(cleanup).Error; err != nil {
			return err
		}
	}
	return tx.Where("invoice_request_id = ?", requestId).Delete(&InvoiceFileUpload{}).Error
}

func WithdrawInvoiceRequest(id int, userId int, notificationFactory InvoiceNotificationFactory) (*InvoiceRequest, error) {
	var request InvoiceRequest
	refundedQuota := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		refundedQuota = 0
		if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvoiceRequestNotFound
			}
			return err
		}
		if request.UserId != userId {
			return ErrInvoiceRequestForbidden
		}
		if request.Status != InvoiceStatusPending {
			return ErrInvoiceWithdrawForbidden
		}
		refunded, err := closePendingInvoiceRequestTx(tx, &request, InvoiceStatusWithdrawn, userId, "")
		if err != nil {
			return err
		}
		if notificationFactory != nil {
			deliveries, err := notificationFactory(&request)
			if err != nil {
				return err
			}
			for _, delivery := range deliveries {
				if _, _, err := EnqueueInvoiceNotificationTx(tx, delivery); err != nil {
					return err
				}
			}
		}
		refundedQuota = refunded
		return nil
	})
	if err == nil {
		recordInvoiceTaxFeeRefund(&request, refundedQuota)
	}
	return &request, err
}

// closePendingInvoiceRequestTx closes a pending request that will never be
// invoiced (rejected, withdrawn or expired): it releases the claimed orders,
// queues stored files for deletion, records the event and credits the tax fee
// charged at submission back to the wallet. The caller must hold the request
// row lock. It returns the quota refunded by this call.
//
// The refund is exactly-once because it is tied to leaving the pending state:
// the status update only matches a row that is still pending, a request can
// leave that state only once, and TaxFeeRefundedTime is written in the same
// statement. A second closer therefore gets ErrInvoiceStatusTransition and the
// whole transaction, including any credit, rolls back.
func closePendingInvoiceRequestTx(tx *gorm.DB, request *InvoiceRequest, status int, operatorId int, reason string) (int, error) {
	if request == nil || request.Status != InvoiceStatusPending ||
		(status != InvoiceStatusRejected && status != InvoiceStatusWithdrawn && status != InvoiceStatusExpired) {
		return 0, ErrInvoiceStatusTransition
	}
	// Credit exactly the quota that was deducted at submission. It is never
	// recomputed from the current tax rate or exchange rate.
	refundQuota := 0
	var user User
	if request.TaxFeeQuota > 0 && request.TaxFeeRefundedTime == 0 {
		if err := common.ValidateWalletQuota(request.TaxFeeQuota); err != nil {
			return 0, err
		}
		// Soft-deleted accounts are still credited so a restored account keeps
		// its balance; a hard-deleted account has nothing left to credit.
		result := lockForUpdate(tx).Unscoped().Select("id", "quota").
			Where("id = ?", request.UserId).Limit(1).Find(&user)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected == 1 {
			if user.Quota > common.MaxWalletQuota-request.TaxFeeQuota {
				return 0, ErrWalletQuotaLimitExceeded
			}
			refundQuota = request.TaxFeeQuota
		} else {
			common.SysError(fmt.Sprintf("invoice request %d tax fee was not refunded: user %d no longer exists", request.Id, request.UserId))
		}
	}

	now := common.GetTimestamp()
	updates := map[string]any{
		"status":           status,
		"updated_time":     now,
		"rejection_reason": reason,
	}
	if refundQuota > 0 {
		updates["tax_fee_refunded_time"] = now
	}
	result := tx.Model(&InvoiceRequest{}).
		Where("id = ? AND status = ?", request.Id, InvoiceStatusPending).
		Updates(updates)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected != 1 {
		return 0, ErrInvoiceStatusTransition
	}
	if refundQuota > 0 {
		credit := tx.Unscoped().Model(&User{}).
			Where("id = ? AND quota <= ?", user.Id, common.MaxWalletQuota-refundQuota).
			Update("quota", gorm.Expr("quota + ?", refundQuota))
		if credit.Error != nil {
			return 0, credit.Error
		}
		if credit.RowsAffected != 1 {
			return 0, ErrWalletQuotaLimitExceeded
		}
	}
	if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceOrderClaim{}).Error; err != nil {
		return 0, err
	}
	if err := queueAndDeleteInvoiceFilesTx(tx, request.Id); err != nil {
		return 0, err
	}
	if err := queueAndDeleteInvoiceUploadsTx(tx, request.Id); err != nil {
		return 0, err
	}
	if err := tx.Create(&InvoiceRequestEvent{
		InvoiceRequestId: request.Id,
		FromStatus:       request.Status,
		ToStatus:         status,
		OperatorId:       operatorId,
		Reason:           reason,
		CreatedTime:      now,
	}).Error; err != nil {
		return 0, err
	}
	request.Status = status
	request.RejectionReason = reason
	request.UpdatedTime = now
	if refundQuota > 0 {
		request.TaxFeeRefundedTime = now
	}
	return refundQuota, nil
}

// recordInvoiceTaxFeeRefund mirrors a committed tax fee refund into the quota
// cache and the user's log, the same way the submission debit is recorded.
func recordInvoiceTaxFeeRefund(request *InvoiceRequest, refundedQuota int) {
	if request == nil || refundedQuota <= 0 {
		return
	}
	if err := cacheIncrUserQuota(request.UserId, int64(refundedQuota)); err != nil {
		common.SysLog(fmt.Sprintf("failed to sync invoice tax fee refund to user quota cache: %v", err))
		_ = invalidateUserCache(request.UserId)
	}
	closure := "已关闭"
	switch request.Status {
	case InvoiceStatusRejected:
		closure = "已驳回"
	case InvoiceStatusWithdrawn:
		closure = "已撤回"
	case InvoiceStatusExpired:
		closure = "已过期"
	}
	RecordLog(request.UserId, LogTypeSystem, common.NewMessage(fmt.Sprintf(
		"发票申请税费退还：申请 #%d %s，退还税费 ¥%.2f",
		request.Id,
		closure,
		float64(request.TaxFeeCents)/100,
	)))
}

// ExpirePendingInvoiceRequests closes every request left pending past cutoff,
// refunding its tax fee, reading candidates in pages of limit ids.
// notificationFactory, when set, receives the applicant's account (nil once
// the account was deleted). A request that cannot be closed (for example
// because the refund would exceed the wallet limit) is logged and skipped so
// it never blocks the requests after it; the next run tries it again. Only a
// failure to list candidates is returned.
func ExpirePendingInvoiceRequests(cutoff int64, limit int, notificationFactory InvoiceUserNotificationFactory) (int, error) {
	if cutoff <= 0 {
		return 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	expired := 0
	// Paging by id past the last examined request keeps a skipped request
	// from being picked up again within this run.
	lastId := 0
	for {
		var ids []int
		if err := DB.Model(&InvoiceRequest{}).
			Where("status = ? AND created_time > 0 AND created_time <= ? AND id > ?", InvoiceStatusPending, cutoff, lastId).
			Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
			return expired, err
		}
		for _, id := range ids {
			lastId = id
			var request InvoiceRequest
			closed := false
			refundedQuota := 0
			err := DB.Transaction(func(tx *gorm.DB) error {
				closed, refundedQuota = false, 0
				if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
					return err
				}
				if request.Status != InvoiceStatusPending || request.CreatedTime > cutoff {
					return nil
				}
				refunded, err := closePendingInvoiceRequestTx(tx, &request, InvoiceStatusExpired, 0, "")
				if err != nil {
					return err
				}
				if notificationFactory != nil {
					var user *User
					var account User
					result := tx.Select("id", "username", "email", "setting").
						Where("id = ?", request.UserId).Limit(1).Find(&account)
					if result.Error != nil {
						return result.Error
					}
					if result.RowsAffected == 1 {
						user = &account
					}
					deliveries, err := notificationFactory(&request, user)
					if err != nil {
						return err
					}
					for _, delivery := range deliveries {
						if _, _, err := EnqueueInvoiceNotificationTx(tx, delivery); err != nil {
							return err
						}
					}
				}
				closed, refundedQuota = true, refunded
				return nil
			})
			if err != nil {
				common.SysError(fmt.Sprintf("failed to expire invoice request %d, skipping it until the next run: %v", id, err))
				continue
			}
			if closed {
				expired++
				recordInvoiceTaxFeeRefund(&request, refundedQuota)
			}
		}
		if len(ids) < limit {
			return expired, nil
		}
	}
}

func QueuePendingInvoiceExpiryWarnings(warningCutoff int64, expiryCutoff int64, limit int, notificationFactory InvoiceNotificationFactory) (int, error) {
	if warningCutoff <= 0 || limit <= 0 {
		return 0, nil
	}
	if limit > 100 {
		limit = 100
	}
	var ids []int
	query := DB.Model(&InvoiceRequest{}).
		Where("status = ? AND expiry_warning_time = 0 AND created_time > 0 AND created_time <= ?", InvoiceStatusPending, warningCutoff)
	if expiryCutoff > 0 {
		query = query.Where("created_time > ?", expiryCutoff)
	}
	if err := query.Order("id ASC").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	queued := 0
	for _, id := range ids {
		err := DB.Transaction(func(tx *gorm.DB) error {
			var request InvoiceRequest
			if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
				return err
			}
			if request.Status != InvoiceStatusPending || request.ExpiryWarningTime != 0 || request.CreatedTime > warningCutoff || (expiryCutoff > 0 && request.CreatedTime <= expiryCutoff) {
				return nil
			}
			if notificationFactory != nil {
				deliveries, err := notificationFactory(&request)
				if err != nil {
					return err
				}
				if len(deliveries) == 0 {
					return nil
				}
				for _, delivery := range deliveries {
					if _, _, err := EnqueueInvoiceNotificationTx(tx, delivery); err != nil {
						return err
					}
				}
			}
			now := common.GetTimestamp()
			if err := tx.Model(&request).Update("expiry_warning_time", now).Error; err != nil {
				return err
			}
			queued++
			return nil
		})
		if err != nil {
			return queued, err
		}
	}
	return queued, nil
}

func PurgeInvoiceRequest(id int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		var request InvoiceRequest
		if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvoiceRequestNotFound
			}
			return err
		}
		if request.Status != InvoiceStatusRejected && request.Status != InvoiceStatusWithdrawn && request.Status != InvoiceStatusExpired {
			return ErrInvoicePurgeForbidden
		}
		if err := queueAndDeleteInvoiceFilesTx(tx, request.Id); err != nil {
			return err
		}
		if err := queueAndDeleteInvoiceUploadsTx(tx, request.Id); err != nil {
			return err
		}
		if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceOrderClaim{}).Error; err != nil {
			return err
		}
		if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceSearchTerm{}).Error; err != nil {
			return err
		}
		if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceRequestEvent{}).Error; err != nil {
			return err
		}
		if err := deleteInvoiceEmailDeliveriesTx(tx, request.Id); err != nil {
			return err
		}
		if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceNotificationDelivery{}).Error; err != nil {
			return err
		}
		return tx.Delete(&request).Error
	})
}

// ListInvoiceRequestEvents returns the request history with OperatorName
// resolved by one batched lookup. System events (operator 0) and operators
// whose account no longer exists keep an empty name.
func ListInvoiceRequestEvents(requestId int) ([]*InvoiceRequestEvent, error) {
	var events []*InvoiceRequestEvent
	if err := DB.Where("invoice_request_id = ?", requestId).Order("id ASC").Find(&events).Error; err != nil {
		return nil, err
	}
	operatorIds := make([]int, 0, len(events))
	for _, event := range events {
		if event.OperatorId > 0 && !slices.Contains(operatorIds, event.OperatorId) {
			operatorIds = append(operatorIds, event.OperatorId)
		}
	}
	if len(operatorIds) == 0 {
		return events, nil
	}
	var operators []User
	if err := DB.Unscoped().Select("id", "username").Where("id IN ?", operatorIds).Find(&operators).Error; err != nil {
		return nil, err
	}
	names := make(map[int]string, len(operators))
	for _, operator := range operators {
		names[operator.Id] = operator.Username
	}
	for _, event := range events {
		event.OperatorName = names[event.OperatorId]
	}
	return events, nil
}

func RedactExpiredInvoiceRequests(cutoff int64, limit int) (int, error) {
	if cutoff <= 0 {
		return 0, nil
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	var ids []int
	err := DB.Model(&InvoiceRequest{}).
		Where("status IN ? AND redacted_time = 0 AND updated_time > 0 AND updated_time <= ?", []int{InvoiceStatusIssued, InvoiceStatusRejected, InvoiceStatusWithdrawn, InvoiceStatusExpired}, cutoff).
		Order("id ASC").Limit(limit).Pluck("id", &ids).Error
	if err != nil {
		return 0, err
	}
	redacted := 0
	for _, id := range ids {
		err = DB.Transaction(func(tx *gorm.DB) error {
			var request InvoiceRequest
			if err := lockForUpdate(tx).First(&request, "id = ?", id).Error; err != nil {
				return err
			}
			if request.RedactedTime != 0 || (request.Status != InvoiceStatusIssued && request.Status != InvoiceStatusRejected && request.Status != InvoiceStatusWithdrawn && request.Status != InvoiceStatusExpired) || request.UpdatedTime > cutoff {
				return nil
			}
			var files []*InvoiceFile
			if err := tx.Where("invoice_request_id = ?", request.Id).Find(&files).Error; err != nil {
				return err
			}
			now := common.GetTimestamp()
			for _, file := range files {
				cleanup := &InvoiceFileCleanup{
					StorageProfileId: file.StorageProfileId,
					StorageType:      file.StorageType,
					StorageKey:       file.StorageKey,
					NextAttemptTime:  now,
					CreatedTime:      now,
				}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(cleanup).Error; err != nil {
					return err
				}
			}
			if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceFile{}).Error; err != nil {
				return err
			}
			if err := tx.Model(&InvoiceRequestEvent{}).Where("invoice_request_id = ?", request.Id).Update("reason", "").Error; err != nil {
				return err
			}
			if err := tx.Where("invoice_request_id = ?", request.Id).Delete(&InvoiceSearchTerm{}).Error; err != nil {
				return err
			}
			if err := expireInvoiceEmailDeliveriesTx(tx, request.Id, now); err != nil {
				return err
			}
			if err := tx.Model(&InvoiceNotificationDelivery{}).Where("invoice_request_id = ? AND delivered_time = 0", request.Id).Updates(map[string]interface{}{
				"recipient":      "",
				"subject":        "",
				"body":           "",
				"last_error":     "",
				"locked_until":   int64(0),
				"delivered_time": now,
				"updated_time":   now,
			}).Error; err != nil {
				return err
			}
			result := tx.Model(&InvoiceRequest{}).Where("id = ?", request.Id).Updates(map[string]interface{}{
				"username":         "",
				"company_name":     "",
				"tax_number":       "",
				"bank_name":        "",
				"bank_account":     "",
				"company_address":  "",
				"company_phone":    "",
				"email":            "",
				"remark":           "",
				"order_numbers":    "",
				"rejection_reason": "",
				"redacted_time":    now,
			}).Error
			if result == nil {
				redacted++
			}
			return result
		})
		if err != nil {
			return redacted, err
		}
	}
	return redacted, nil
}

func TouchInvoiceRequest(id int) error {
	return DB.Model(&InvoiceRequest{}).Where("id = ?", id).
		Update("updated_time", common.GetTimestamp()).Error
}
