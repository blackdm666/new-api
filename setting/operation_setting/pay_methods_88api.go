package operation_setting

import "strings"

// VisiblePayMethods returns the PayMethods entries offered on the top-up
// page, in their configured order.
//
// 88API: an entry marked "hidden": "true" is kept for programmatic use only.
// It still passes ContainsPayMethod and keeps its min_topup and receipt name,
// so API-only flows (the USDT top-up API creates usdt.trc20 orders) keep
// working while the page offers a single merged entry whose network the payer
// picks at checkout.
func VisiblePayMethods() []map[string]string {
	visible := make([]map[string]string, 0, len(PayMethods))
	for _, payMethod := range PayMethods {
		if strings.EqualFold(strings.TrimSpace(payMethod["hidden"]), "true") {
			continue
		}
		visible = append(visible, payMethod)
	}
	return visible
}
