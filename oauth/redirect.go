package oauth

import (
	"net"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// defaultOAuthSiteHosts lists the site domains that may complete an OAuth
// login besides the one in ServerAddress. The browser builds redirect_uri from
// its own origin, so the token exchange must send the same origin back.
const defaultOAuthSiteHosts = "88api.ai,88api.net"

// oauthSiteHosts can be overridden with OAUTH_SITE_HOSTS (comma separated);
// set it to "none" to only ever use ServerAddress.
func oauthSiteHosts() []string {
	raw, ok := os.LookupEnv("OAUTH_SITE_HOSTS")
	if !ok {
		raw = defaultOAuthSiteHosts
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "none") {
		return nil
	}
	hosts := []string{}
	for _, h := range strings.Split(raw, ",") {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// oauthSiteOrigin returns the origin to use in redirect_uri for the token
// exchange: the request's own https origin when its host is an allowed site
// domain, otherwise ServerAddress.
func oauthSiteOrigin(c *gin.Context) string {
	if origin, ok := oauthRequestSiteOrigin(c); ok {
		return origin
	}
	return strings.TrimRight(system_setting.ServerAddress, "/")
}

// oauthRequestSiteOrigin returns the request's https origin and true only when
// the request host is one of the allowed site domains.
func oauthRequestSiteOrigin(c *gin.Context) (string, bool) {
	if c == nil || c.Request == nil {
		return "", false
	}
	host := strings.ToLower(strings.TrimSpace(c.Request.Host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if host == "" {
		return "", false
	}
	for _, allowed := range oauthSiteHosts() {
		if host == allowed {
			return "https://" + host, true
		}
	}
	return "", false
}
