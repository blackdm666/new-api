package service

import (
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// clientLeftUsageForLog describes the usage read after the client disconnected
// and what the request would have cost under its own pricing. It only quotes:
// the request has already been settled, and its quota clamp is left untouched.
func clientLeftUsageForLog(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) map[string]any {
	left := relayInfo.ClientLeftUsage
	entry := map[string]any{"read_ms": left.ReadMs}
	if left.ReadLimitReached {
		entry["read_limit_reached"] = true
	}
	if left.Usage == nil {
		return entry
	}

	settledClamp := relayInfo.QuotaClamp
	usage := effectiveBillingUsage(left.Usage)
	summary := calculateTextQuotaSummary(ctx, relayInfo, usage)
	quota := summary.Quota
	if snap := relayInfo.TieredBillingSnapshot; snap != nil {
		usedVars := billingexpr.UsedVarsByHash(snap.ExprString, snap.ExprHash)
		tokens := BuildTieredTokenParams(usage, summary.IsClaudeUsageSemantic, usedVars)
		if ok, tieredQuota, result := TryTieredSettle(relayInfo, tokens); ok {
			quota = composeTieredTextQuota(relayInfo, summary, tieredQuota, result)
		}
	}
	relayInfo.QuotaClamp = settledClamp

	entry["prompt_tokens"] = summary.PromptTokens
	entry["completion_tokens"] = summary.CompletionTokens
	entry["cache_tokens"] = summary.CacheTokens
	entry["unbilled_quota"] = quota
	return entry
}
