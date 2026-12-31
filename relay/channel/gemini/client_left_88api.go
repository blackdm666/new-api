package gemini

import (
	"io"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting"

	"github.com/gin-gonic/gin"
)

// clientLeftReadLimit bounds how long a response nobody waits for is read.
var clientLeftReadLimit = 30 * time.Second

// recordClientLeftUsage handles a stream whose client disconnected before the
// upstream answered. The upstream request does not follow the client context,
// so the answer still arrives and the upstream may charge for it, while the
// stream scanner drops it unread and settles at zero. For listed channels the
// usage is read and kept for the admin log; nothing is sent or charged. It
// reports whether it consumed the stream.
func recordClientLeftUsage(c *gin.Context, info *relaycommon.RelayInfo, body io.ReadCloser) bool {
	clientErr := c.Request.Context().Err()
	if clientErr == nil || !setting.IsClientLeftUsageChannel(info.ChannelId) {
		return false
	}
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, clientErr)

	defer body.Close()
	start := time.Now()
	limit := time.AfterFunc(clientLeftReadLimit, func() { _ = body.Close() })
	var metadata *dto.GeminiUsageMetadata
	scanner := helper.NewStreamScanner(body)
	for scanner.Scan() {
		data, ok := strings.CutPrefix(scanner.Text(), "data:")
		if !ok {
			continue
		}
		var frame dto.GeminiChatResponse
		if err := common.UnmarshalJsonStr(data, &frame); err != nil {
			continue
		}
		if usage := frame.GetUsageMetadata(); dto.HasGeminiUsageMetadataTokens(usage) {
			metadata = dto.MergeGeminiUsageMetadataNonZero(metadata, usage)
		}
	}

	info.ClientLeftUsage = &relaycommon.ClientLeftUsage{
		ReadLimitReached: !limit.Stop(),
		ReadMs:           time.Since(start).Milliseconds(),
	}
	if metadata != nil {
		usage := buildUsageFromGeminiMetadata(metadata, info.GetEstimatePromptTokens())
		info.ClientLeftUsage.Usage = &usage
	}
	logger.LogError(c, common.LogText("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	return true
}
