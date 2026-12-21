package gemini

import (
	"context"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func countGeminiImageAlerts(channelId int) int {
	n := 0
	geminiImageAlertSent.Range(func(k, _ any) bool {
		if k == fmt.Sprintf("gemini_image_alert:%d", channelId) {
			n++
		}
		return true
	})
	return n
}

func TestGeminiImageAlertIsDailyPerChannelAndSkipsGoneClients(t *testing.T) {
	prev := common.RedisEnabled
	common.RedisEnabled = false
	prevNotify := geminiImageAlertNotify
	geminiImageAlertNotify = func(string, func(string) (string, string)) {}
	t.Cleanup(func() { common.RedisEnabled = prev; geminiImageAlertNotify = prevNotify })

	newCtx := func(cancelled bool) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest("POST", "/v1beta/models/x:generateContent", nil)
		if cancelled {
			ctx, cancel := context.WithCancel(req.Context())
			cancel()
			req = req.WithContext(ctx)
		}
		c.Request = req
		return c
	}
	newInfo := func(id int) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{OriginModelName: "gemini-nano-banana-3", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id}}
	}

	// A client that gave up does not raise an alert.
	geminiNoImageError(newCtx(true), newInfo(990001), false)
	if n := countGeminiImageAlerts(990001); n != 0 {
		t.Fatalf("alert recorded for a cancelled client: %d", n)
	}

	// Both kinds share one daily slot per channel.
	alertGeminiImageChannel(newCtx(false), newInfo(990002), geminiImageAlertFileData)
	first, _ := geminiImageAlertSent.Load("gemini_image_alert:990002")
	geminiNoImageError(newCtx(false), newInfo(990002), false)
	second, _ := geminiImageAlertSent.Load("gemini_image_alert:990002")
	if first == nil || first != second {
		t.Fatalf("second alert in the same day was not suppressed: %v %v", first, second)
	}
	if geminiImageAlertWindow.Hours() != 24 {
		t.Fatalf("alert window = %v, want 24h", geminiImageAlertWindow)
	}
}
