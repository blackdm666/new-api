package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// paymentReturnPath builds a return page on ServerAddress. Use it only where
// the request host says nothing about the customer's site domain.
func paymentReturnPath(suffix string) string {
	base := strings.TrimRight(system_setting.ServerAddress, "/")
	return base + suffix
}

// requestSiteAddress is the site domain the customer is using (88api.ai or
// 88api.net), falling back to ServerAddress.
func requestSiteAddress(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return strings.TrimRight(system_setting.ServerAddress, "/")
	}
	return system_setting.SiteAddressForHost(c.Request.Host)
}

// requestReturnPath builds a payment return page on the customer's site
// domain, so a customer paying from 88api.net comes back to 88api.net.
func requestReturnPath(c *gin.Context, suffix string) string {
	return requestSiteAddress(c) + suffix
}
