package oauth

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestOIDCProvider_GetName(t *testing.T) {
	settings := system_setting.GetOIDCSettings()
	originalDisplayName := settings.DisplayName
	defer func() { settings.DisplayName = originalDisplayName }()

	p := &OIDCProvider{}

	settings.DisplayName = ""
	assert.Equal(t, "OIDC", p.GetName())

	settings.DisplayName = "  Acme SSO  "
	assert.Equal(t, "Acme SSO", p.GetName())
}

// The token exchange must send back the redirect_uri the browser used, which
// is built from the page origin; only listed site domains may replace
// ServerAddress, so a forged Host cannot steer the redirect_uri elsewhere.
func TestOAuthSiteOrigin(t *testing.T) {
	original := system_setting.ServerAddress
	defer func() { system_setting.ServerAddress = original }()
	system_setting.ServerAddress = "https://88api.net/"

	cases := []struct {
		name string
		env  *string
		host string
		want string
	}{
		{name: "old domain", host: "88api.ai", want: "https://88api.ai"},
		{name: "new domain with port and case", host: "88API.net:443", want: "https://88api.net"},
		{name: "unlisted host falls back", host: "evil.example.com", want: "https://88api.net"},
		{name: "api subdomain falls back", host: "api.88api.ai", want: "https://88api.net"},
		{name: "empty host falls back", host: "", want: "https://88api.net"},
		{name: "disabled by env", env: new("none"), host: "88api.ai", want: "https://88api.net"},
		{name: "custom env list", env: new("example.org"), host: "example.org", want: "https://example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.env != nil {
				t.Setenv("OAUTH_SITE_HOSTS", *tc.env)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("GET", "/api/oauth/google", nil)
			c.Request.Host = tc.host
			assert.Equal(t, tc.want, oauthSiteOrigin(c))
		})
	}
	assert.Equal(t, "https://88api.net", oauthSiteOrigin(nil))
}
