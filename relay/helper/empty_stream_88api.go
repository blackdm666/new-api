package helper

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/i18n"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
)

// EmptyStreamError returns the failure for a stream upstream cut off before it
// delivered anything, or nil when the stream settles normally: upstream
// finished or refused the response, the client left, or writing to it failed.
// The caller has checked that there was no output (reasoning and tool calls
// are output) and no upstream usage. Once events reached the client
// (streamStarted) the request can no longer move to another channel, but the
// error still releases the charge.
func EmptyStreamError(c *gin.Context, info *relaycommon.RelayInfo, streamStarted bool) *types.NewAPIError {
	outcome := info.StreamStatus.OutcomeSnapshot()
	if outcome.Response != relaycommon.ResponseOutcomeUnknown || info.PerformanceBusinessRejection || requestContextDone(c) {
		return nil
	}
	statusCode := http.StatusBadGateway
	switch outcome.EndReason {
	case relaycommon.StreamEndReasonEOF, relaycommon.StreamEndReasonDone, relaycommon.StreamEndReasonScannerErr:
	case relaycommon.StreamEndReasonTimeout:
		// The client already waited the whole streaming timeout; 504 is not retried.
		statusCode = http.StatusGatewayTimeout
	default:
		return nil
	}
	apiErr := types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgRelayEmptyStream)), types.ErrorCodeEmptyResponse, statusCode)
	if streamStarted {
		types.ErrOptionWithSkipRetry()(apiErr)
	}
	return apiErr
}
