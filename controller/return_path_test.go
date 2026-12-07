package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestPaymentReturnPathUsesDefaultDashboardRoutes(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://dashboard.example.com/"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	assert.Equal(
		t,
		"https://dashboard.example.com/wallet?pay=success",
		paymentReturnPath("/wallet?pay=success"),
	)
	assert.Equal(
		t,
		"https://dashboard.example.com/usage-logs",
		paymentReturnPath("/usage-logs"),
	)
}

func TestRequestReturnPathFollowsSiteDomain(t *testing.T) {
	previousAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://88api.ai"
	t.Cleanup(func() { system_setting.ServerAddress = previousAddress })

	for host, want := range map[string]string{
		"88api.net":     "https://88api.net/usage-logs",
		"88api.ai":      "https://88api.ai/usage-logs",
		"api.88api.net": "https://88api.net/usage-logs",
		"evil.com":      "https://88api.ai/usage-logs",
	} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/user/pay", nil)
		c.Request.Host = host
		assert.Equal(t, want, requestReturnPath(c, "/usage-logs"), host)
	}
	assert.Equal(t, "https://88api.ai/wallet", requestReturnPath(nil, "/wallet"))
}
