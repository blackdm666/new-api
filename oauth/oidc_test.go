package oauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

type telegramTokenEndpointReached struct{}

func (telegramTokenEndpointReached) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("token endpoint reached")
}

// Telegram returns to the site the login started on, and the token exchange
// only accepts ServerAddress or an allowed site domain as redirect_uri.
func TestTelegramRedirectFollowsSiteDomain(t *testing.T) {
	oldEnabled, oldSettings, oldServer := common.TelegramOAuthEnabled, *system_setting.GetTelegramSettings(), system_setting.ServerAddress
	t.Cleanup(func() {
		common.TelegramOAuthEnabled, *system_setting.GetTelegramSettings(), system_setting.ServerAddress = oldEnabled, oldSettings, oldServer
	})
	common.TelegramOAuthEnabled = true
	*system_setting.GetTelegramSettings() = system_setting.TelegramSettings{ClientID: "12345", ClientSecret: "secret"}
	system_setting.ServerAddress = "https://88api.ai/"

	flowFor := func(host string) *TelegramOAuthFlow {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/oauth/state", nil)
		c.Request.Host = host
		flow, err := NewTelegramOAuthFlow(c)
		require.NoError(t, err)
		return flow
	}
	net := flowFor("88api.net")
	assert.Equal(t, "https://88api.net/oauth/telegram", net.RedirectURI)
	assert.Contains(t, net.AuthorizationURL("s"), "redirect_uri=https%3A%2F%2F88api.net%2Foauth%2Ftelegram")
	assert.Equal(t, "https://88api.ai/oauth/telegram", flowFor("88api.ai").RedirectURI)
	assert.Equal(t, "https://88api.ai/oauth/telegram", flowFor("evil.example.com").RedirectURI)

	provider := NewTelegramProvider(&http.Client{Transport: telegramTokenEndpointReached{}})
	exchange := func(redirectURI string) error {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Set(TelegramOAuthFlowContextKey, &TelegramOAuthFlow{CodeVerifier: "v", ClientID: "12345", RedirectURI: redirectURI})
		_, err := provider.ExchangeToken(context.Background(), "code", c)
		return err
	}
	for _, allowed := range []string{"https://88api.ai/oauth/telegram", "https://88api.net/oauth/telegram"} {
		assert.ErrorContains(t, exchange(allowed), "token endpoint reached", allowed)
	}
	assert.Equal(t, ErrTelegramOAuthFailed, exchange("https://evil.example.com/oauth/telegram"))

	t.Setenv("OAUTH_SITE_HOSTS", "none")
	assert.Equal(t, "https://88api.ai/oauth/telegram", flowFor("88api.net").RedirectURI)
	assert.Equal(t, ErrTelegramOAuthFailed, exchange("https://88api.net/oauth/telegram"))
}
