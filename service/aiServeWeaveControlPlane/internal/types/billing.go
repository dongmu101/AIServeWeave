package types

import "time"

// Money and credits cross this API as integers: credits in micro-credits
// (one million to a credit) and money in the currency's minor unit. Both stay
// below 2^53 for any real balance, so a JavaScript client reads them exactly.
//
// 金额与美元以整数形式穿过本 API：美元以 micro 点为单位（一百万为一点），金额以货币
// 最小单位计。任何真实余额都低于 2^53，因此 JavaScript 客户端能精确读取。

// CreditPackage is one purchasable package.
//
// CreditPackage 是一个可购买的充值包。
type CreditPackage struct {
	ID                       string `json:"id"`
	Name                     string `json:"name"`
	Kind                     string `json:"kind"`
	CreditsMicro             int64  `json:"credits_micro,omitempty"`
	PriceMinor               int64  `json:"price_minor,omitempty"`
	Currency                 string `json:"currency"`
	CreditsPerMinorUnitMicro int64  `json:"credits_per_minor_unit_micro,omitempty"`
	MinAmountMinor           int64  `json:"min_amount_minor,omitempty"`
	MaxAmountMinor           int64  `json:"max_amount_minor,omitempty"`
	Active                   bool   `json:"active"`
	SortOrder                int64  `json:"sort_order"`
	DodoProductID            string `json:"dodo_product_id,omitempty"`
	// DodoAvailable and EzfpAvailable, on the tenant's view, tell through
	// which providers the package can be bought now.
	//
	// DodoAvailable 与 EzfpAvailable 在租户视图中表示此刻可以经哪些服务商购买该充值包。
	DodoAvailable *bool     `json:"dodo_available,omitempty"`
	EzfpAvailable *bool     `json:"ezfp_available,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// BillingOverviewResponse is GET /admin/v1/billing.
//
// BillingOverviewResponse 是 GET /admin/v1/billing 的响应。
type BillingOverviewResponse struct {
	Mode         string `json:"mode"`
	BalanceMicro int64  `json:"balance_micro"`
	// PurchasedBalanceMicro and GiftBalanceMicro split BalanceMicro into
	// purchased and gift credits; usage spends gift credits first.
	//
	// PurchasedBalanceMicro 与 GiftBalanceMicro 把 BalanceMicro 分为购买美元与赠送
	// 美元；用量先扣赠送美元。
	PurchasedBalanceMicro int64           `json:"purchased_balance_micro"`
	GiftBalanceMicro      int64           `json:"gift_balance_micro"`
	Blocked               bool            `json:"blocked"`
	HasCustomer           bool            `json:"has_customer"`
	Packages              []CreditPackage `json:"packages"`
	// RefundWindowDays is how long after a purchase the tenant may ask for a
	// refund; zero means it may not.
	//
	// RefundWindowDays 是购买后租户可申请退款的天数；为零表示不可申请。
	RefundWindowDays int `json:"refund_window_days"`
	// PaymentMethods reports which ways to pay the deployment offers.
	//
	// PaymentMethods 报告部署提供的付款方式。
	PaymentMethods PaymentMethods `json:"payment_methods"`
}

// PaymentMethods is which payment providers are configured: Dodo and Ezfp
// (易支付, CNY items only) for credit packages and fiat checkouts, Alipay
// (一人付) for redeeming Alipay quota. EzfpTypes are the 易支付 payment types
// a tenant may choose, of alipay, wxpay and usdt.
//
// PaymentMethods 是已配置的支付服务商：Dodo 与 Ezfp（易支付，仅限 CNY 商品）用于充值包
// 与法币结账，Alipay（一人付）用于兑换支付宝额度。EzfpTypes 是租户可选的易支付付款方式，
// 取自 alipay、wxpay 与 usdt。
type PaymentMethods struct {
	Dodo      bool     `json:"dodo"`
	Alipay    bool     `json:"alipay"`
	Ezfp      bool     `json:"ezfp"`
	EzfpTypes []string `json:"ezfp_types"`
}

// CheckoutRequest is POST /admin/v1/billing/checkout. AmountMinor is the
// chosen amount for a custom package and omitted for a fixed one. Provider
// and PayType choose 易支付 ("ezfp" with "alipay", "wxpay" or "usdt"); omitted, the
// checkout is Dodo's.
//
// CheckoutRequest 是 POST /admin/v1/billing/checkout 的请求。AmountMinor 是自定义
// 充值包所选的金额，固定充值包省略。Provider 与 PayType 选择易支付（"ezfp" 搭配 "alipay"、
// "wxpay" 或 "usdt"）；省略时为 Dodo 结账。
type CheckoutRequest struct {
	PackageID   string `json:"package_id"`
	AmountMinor int64  `json:"amount_minor,omitempty"`
	Provider    string `json:"provider,omitempty"`
	PayType     string `json:"pay_type,omitempty"`
}

// CheckoutResponse carries the hosted checkout page to send the tenant to.
//
// CheckoutResponse 携带要把租户送往的托管结账页面。
type CheckoutResponse struct {
	OrderID     string `json:"order_id"`
	CheckoutURL string `json:"checkout_url"`
}

// PortalResponse carries a one-time customer portal link.
//
// PortalResponse 携带一次性的客户门户链接。
type PortalResponse struct {
	URL string `json:"url"`
}

// LedgerEntry is one balance change. TenantID is omitted on the tenant's own
// view.
//
// LedgerEntry 是一次余额变动。租户自己的视图省略 TenantID。
type LedgerEntry struct {
	ID                string    `json:"id"`
	TenantID          string    `json:"tenant_id,omitempty"`
	Kind              string    `json:"kind"`
	AmountMicro       int64     `json:"amount_micro"`
	BalanceAfterMicro int64     `json:"balance_after_micro"`
	Ref               string    `json:"ref"`
	CreatedAt         time.Time `json:"created_at"`
	// GiftAmountMicro is the gift part of AmountMicro (the rest is purchased
	// credits) and GiftBalanceAfterMicro the gift part of BalanceAfterMicro.
	//
	// GiftAmountMicro 是 AmountMicro 中赠送的部分（其余为购买美元），
	// GiftBalanceAfterMicro 是 BalanceAfterMicro 中赠送的部分。
	GiftAmountMicro       int64 `json:"gift_amount_micro"`
	GiftBalanceAfterMicro int64 `json:"gift_balance_after_micro"`
	// PeriodStart, PeriodEnd and RequestCount are set on a usage entry
	// written by this release: the first and last charge it covers and how
	// many charged requests.
	//
	// PeriodStart、PeriodEnd 与 RequestCount 出现在本版本写入的用量账目上：它涵盖的
	// 第一笔与最后一笔扣费，以及扣费请求数。
	PeriodStart  *time.Time `json:"period_start,omitempty"`
	PeriodEnd    *time.Time `json:"period_end,omitempty"`
	RequestCount int64      `json:"request_count,omitempty"`
}

// PendingUsage is usage already taken off the balance but not yet sealed
// into a ledger entry. AmountMicro is negative, like a usage entry's: the
// latest entry's balance_after plus AmountMicro is the balance.
//
// PendingUsage 是已经从余额中扣除、但尚未封账成账目的用量。AmountMicro 与用量账目一样
// 为负数：最新一条账目的 balance_after 加上 AmountMicro 就是余额。
type PendingUsage struct {
	AmountMicro int64 `json:"amount_micro"`
	// GiftAmountMicro is the part of AmountMicro taken from gift credits.
	//
	// GiftAmountMicro 是 AmountMicro 中从赠送美元扣除的部分。
	GiftAmountMicro int64      `json:"gift_amount_micro"`
	RequestCount    int64      `json:"request_count"`
	Since           *time.Time `json:"since,omitempty"`
	Last            *time.Time `json:"last,omitempty"`
	SealAt          *time.Time `json:"seal_at,omitempty"`
}

// LedgerListResponse is one page of ledger entries. PendingUsage is present
// when the list is one tenant's (the tenant's own, or the operator's with a
// tenant_id) and something is accumulating.
//
// LedgerListResponse 是一页账目。列表属于单一租户（租户自己的，或运维带 tenant_id 查询
// 的）且有累计时，带有 PendingUsage。
type LedgerListResponse struct {
	Items        []LedgerEntry `json:"items"`
	NextCursor   string        `json:"next_cursor,omitempty"`
	PendingUsage *PendingUsage `json:"pending_usage,omitempty"`
}

// CheckoutOrder is one purchase attempt. TenantID is omitted on the tenant's
// own view.
//
// CheckoutOrder 是一次购买尝试。租户自己的视图省略 TenantID。
type CheckoutOrder struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id,omitempty"`
	PackageID     string `json:"package_id"`
	AmountMinor   int64  `json:"amount_minor"`
	Currency      string `json:"currency"`
	CreditsMicro  int64  `json:"credits_micro"`
	RefundedMinor int64  `json:"refunded_minor"`
	// PaidAmountMinor and PaidCurrency are what the payment charged, tax
	// included; refunds are in these terms. Zero and empty until paid.
	//
	// PaidAmountMinor 与 PaidCurrency 是付款实际收取的金额（含税）；退款以它们为口径。
	// 付款之前为零值。
	PaidAmountMinor int64  `json:"paid_amount_minor"`
	PaidCurrency    string `json:"paid_currency"`
	// RefundableMinor, in PaidCurrency, is on the tenant's view what the
	// tenant may ask to refund now (window, unused credits, no refund in
	// progress), and on the operator's view what of the payment is not
	// refunded yet. Zero when nothing may be.
	//
	// RefundableMinor 以 PaidCurrency 计：在租户视图中是租户此刻可申请退款的金额
	// （期限内、未用美元、没有进行中的退款）；在运维视图中是付款中尚未退款的金额。不可
	// 退款时为零。
	RefundableMinor int64 `json:"refundable_minor"`
	// AccountID is set on a fiat monthly-account order, whose PackageID is
	// empty. AccountExpiresAt is the expiry its payment granted; a paid
	// account order without it could not be granted and awaits a refund.
	//
	// AccountID 只在法币包月账号订单上出现，此时 PackageID 为空。AccountExpiresAt 是其
	// 付款开通到的到期时间；已付款却没有它的账号订单未能开通，等待退款。
	AccountID        string     `json:"account_id,omitempty"`
	AccountExpiresAt *time.Time `json:"account_expires_at,omitempty"`
	// PresaleID is set on a presale order, whose PackageID is empty too. A
	// paid presale order without AccountExpiresAt is waiting for an
	// operator to assign its account; once assigned it carries AccountID
	// and AccountExpiresAt.
	//
	// PresaleID 只在预售订单上出现，此时 PackageID 同样为空。已付款却没有
	// AccountExpiresAt 的预售订单正在等待运维分配账号；分配后带有 AccountID 与
	// AccountExpiresAt。
	PresaleID string `json:"presale_id,omitempty"`
	// AlipayAmount is the Alipay units a presale order was paid with; absent
	// for an order paid through Dodo. Such an order has no refund.
	//
	// AlipayAmount 是预售订单用支付宝额度支付的单位数；经 Dodo 付款的订单没有该字段。这类
	// 订单没有退款。
	AlipayAmount int64 `json:"alipay_amount,omitempty"`
	// Provider is who takes the payment: "dodo", "ezfp" (易支付) or "opcpay"
	// (一人付 quota). PayType is the 易支付 payment type, empty otherwise.
	//
	// Provider 是收取付款的服务商："dodo"、"ezfp"（易支付）或 "opcpay"（一人付额度）。
	// PayType 是易支付付款方式，其他服务商为空。
	Provider string `json:"provider"`
	PayType  string `json:"pay_type"`
	Status   string `json:"status"`
	// PaymentID is the provider's payment: Dodo's payment id, or 易支付's
	// trade number.
	//
	// PaymentID 是服务商的付款：Dodo 的付款 id，或易支付的交易号。
	PaymentID string    `json:"payment_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OrderListResponse is one page of orders.
//
// OrderListResponse 是一页订单。
type OrderListResponse struct {
	Items      []CheckoutOrder `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// CreditPackageRequest creates or replaces a package.
//
// CreditPackageRequest 创建或替换一个充值包。
type CreditPackageRequest struct {
	Name                     string `json:"name"`
	Kind                     string `json:"kind"`
	DodoProductID            string `json:"dodo_product_id"`
	CreditsMicro             int64  `json:"credits_micro"`
	PriceMinor               int64  `json:"price_minor"`
	Currency                 string `json:"currency"`
	CreditsPerMinorUnitMicro int64  `json:"credits_per_minor_unit_micro"`
	MinAmountMinor           int64  `json:"min_amount_minor"`
	MaxAmountMinor           int64  `json:"max_amount_minor"`
	Active                   bool   `json:"active"`
	SortOrder                int64  `json:"sort_order"`
}

// CreditPackageListResponse is every package.
//
// CreditPackageListResponse 是全部充值包。
type CreditPackageListResponse struct {
	Items []CreditPackage `json:"items"`
}

// BillingTenant is one tenant with its billing state.
//
// BillingTenant 是一个租户及其计费状态。
type BillingTenant struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	// OwnerEmail is the sign-in email of the tenant's oldest active owner (the
	// oldest owner when none is active), omitted when it has no owner.
	//
	// OwnerEmail 是租户最早的有效 owner 的登录邮箱（没有有效 owner 时取最早的
	// owner）；没有 owner 时省略。
	OwnerEmail   string `json:"owner_email,omitempty"`
	Mode         string `json:"mode"`
	BalanceMicro int64  `json:"balance_micro"`
	// PurchasedBalanceMicro and GiftBalanceMicro split BalanceMicro.
	//
	// PurchasedBalanceMicro 与 GiftBalanceMicro 是 BalanceMicro 的两部分。
	PurchasedBalanceMicro int64     `json:"purchased_balance_micro"`
	GiftBalanceMicro      int64     `json:"gift_balance_micro"`
	Blocked               bool      `json:"blocked"`
	CreatedAt             time.Time `json:"created_at"`
	// PricePlanID is the tenant's current price plan, present only when
	// billing is enabled.
	//
	// PricePlanID 是租户当前所属的价格方案，只在开启计费时出现。
	PricePlanID string `json:"price_plan_id,omitempty"`
	// PendingUsage is the usage not yet sealed into a ledger entry, when
	// any.
	//
	// PendingUsage 是尚未封账成账目的用量；没有时省略。
	PendingUsage *PendingUsage `json:"pending_usage,omitempty"`
}

// BillingTenantListResponse is one page of tenants with billing state.
//
// BillingTenantListResponse 是一页带计费状态的租户。
type BillingTenantListResponse struct {
	Items      []BillingTenant `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// BillingModeRequest sets a tenant's billing mode.
//
// BillingModeRequest 设置租户的计费模式。
type BillingModeRequest struct {
	Mode string `json:"mode"`
}

// CreditAdjustRequest adds AmountMicro (negative to deduct) to a tenant's
// balance; Reason is recorded on the ledger entry. CreditType is "gift" (the
// default when empty) or "purchased": the part of the balance it moves.
//
// CreditAdjustRequest 把 AmountMicro（为负则扣减）记入租户余额；Reason 记录在账目上。
// CreditType 为 "gift"（为空时的默认值）或 "purchased"：变动的是余额的哪一部分。
type CreditAdjustRequest struct {
	AmountMicro int64  `json:"amount_micro"`
	CreditType  string `json:"credit_type,omitempty"`
	Reason      string `json:"reason"`
}

// BillingSettingsResponse is GET and PUT /operator/v1/billing/settings.
// Saved is false while the config file's Billing.SignupGrantCredits stands
// in; UpdatedBy and UpdatedAt describe the last save.
//
// BillingSettingsResponse 是 GET 与 PUT /operator/v1/billing/settings 的响应。仍由
// 配置文件的 Billing.SignupGrantCredits 代替时 Saved 为 false；UpdatedBy 与 UpdatedAt
// 描述最近一次保存。
type BillingSettingsResponse struct {
	SignupGrantMicro int64      `json:"signup_grant_micro"`
	Saved            bool       `json:"saved"`
	UpdatedBy        string     `json:"updated_by,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
}

// BillingSettingsRequest is PUT /operator/v1/billing/settings.
// SignupGrantMicro is the micro-credits a self-registered tenant is given;
// zero turns the grant off.
//
// BillingSettingsRequest 是 PUT /operator/v1/billing/settings 的请求。
// SignupGrantMicro 是自助注册的租户获赠的 micro 美元；为零时关闭赠送。
type BillingSettingsRequest struct {
	SignupGrantMicro *int64 `json:"signup_grant_micro"`
}

// RefundRequest is one refund of one order. AmountMinor is in Currency, the
// payment's, tax included; CreditsMicro is what approval held off the
// balance. ReviewedBy and TenantID appear on the operator's view only.
//
// RefundRequest 是一个订单的一次退款。AmountMinor 以付款币种 Currency 计，含税；
// CreditsMicro 是批准时从余额中冻结的美元。ReviewedBy 与 TenantID 只出现在运维视图中。
type RefundRequest struct {
	ID           string    `json:"id"`
	TenantID     string    `json:"tenant_id,omitempty"`
	OrderID      string    `json:"order_id"`
	Source       string    `json:"source"`
	Status       string    `json:"status"`
	AmountMinor  int64     `json:"amount_minor"`
	Currency     string    `json:"currency"`
	CreditsMicro int64     `json:"credits_micro"`
	Reason       string    `json:"reason"`
	ReviewNote   string    `json:"review_note,omitempty"`
	Failure      string    `json:"failure,omitempty"`
	RefundID     string    `json:"refund_id,omitempty"`
	RequestedBy  string    `json:"requested_by"`
	ReviewedBy   string    `json:"reviewed_by,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// RefundRequestListResponse is one page of refund requests.
//
// RefundRequestListResponse 是一页退款申请。
type RefundRequestListResponse struct {
	Items      []RefundRequest `json:"items"`
	NextCursor string          `json:"next_cursor,omitempty"`
}

// RefundCreateRequest asks for a refund of an order: a tenant's request or
// an operator's direct refund. AmountMinor, in the payment's currency, is
// omitted to ask for everything allowed.
//
// RefundCreateRequest 请求对一个订单退款：租户的申请或运维的直接退款。AmountMinor 以
// 付款币种计，省略时表示申请允许的全部金额。
type RefundCreateRequest struct {
	AmountMinor int64  `json:"amount_minor,omitempty"`
	Reason      string `json:"reason"`
}

// RefundReviewRequest is an operator's answer to a refund request: approve
// (AmountMinor, when set, lowers the amount), reject, or mark failed, with
// Note as the remark.
//
// RefundReviewRequest 是运维对一个退款申请的答复：批准（AmountMinor 设置时调低金额）、
// 驳回或标记失败，Note 为备注。
type RefundReviewRequest struct {
	AmountMinor int64  `json:"amount_minor,omitempty"`
	Note        string `json:"note,omitempty"`
}
