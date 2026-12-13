package operation_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVisiblePayMethodsHidesMarkedEntriesButKeepsThemPayable(t *testing.T) {
	original := PayMethods
	t.Cleanup(func() { PayMethods = original })

	require.NoError(t, UpdatePayMethodsByJsonString(`[
		{"name":"Alipay","type":"alipayglobal","icon":"SiAlipay"},
		{"name":"Crypto","type":"crypto","icon":"SiTether","min_topup":"100"},
		{"name":"USDT (TRC20)","type":"usdt.trc20","icon":"SiTether","min_topup":"100","hidden":"true"},
		{"name":"Card","type":"digiseller","hidden":"false"},
		{"name":"Legacy","type":"legacy","hidden":" TRUE "}
	]`))

	types := make([]string, 0, len(PayMethods))
	for _, payMethod := range VisiblePayMethods() {
		types = append(types, payMethod["type"])
	}
	assert.Equal(t, []string{"alipayglobal", "crypto", "digiseller"}, types)

	// Hidden entries stay configured, so API-only flows can still create orders with them.
	assert.True(t, ContainsPayMethod("usdt.trc20"))
	assert.True(t, ContainsPayMethod("legacy"))
	assert.Len(t, PayMethods, 5)
}
