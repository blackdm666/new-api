package middleware

import "github.com/gin-gonic/gin"

const (
	// USDTTopUpUserRateLimitNum and USDTTopUpUserRateLimitDuration bound USDT
	// top-up order creation per signed-in account (88API), on top of the
	// per-IP CriticalRateLimit, so rotating proxies cannot flood the gateway.
	USDTTopUpUserRateLimitNum      = 10
	USDTTopUpUserRateLimitDuration = 60 * 60
)

// USDTTopUpUserRateLimit limits USDT top-up order creation per account. It
// must run after UserAuth.
func USDTTopUpUserRateLimit() func(c *gin.Context) {
	return userRateLimitFactory(USDTTopUpUserRateLimitNum, USDTTopUpUserRateLimitDuration, "USDTU")
}
