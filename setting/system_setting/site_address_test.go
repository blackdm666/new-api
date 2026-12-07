package system_setting

import "testing"

func TestSiteAddressForHost(t *testing.T) {
	old := ServerAddress
	t.Cleanup(func() { ServerAddress = old })
	ServerAddress = "https://88api.ai/"

	cases := []struct {
		name, env, host, want string
		setEnv                bool
	}{
		{name: "main domain", host: "88api.ai", want: "https://88api.ai"},
		{name: "mainland domain", host: "88api.net", want: "https://88api.net"},
		{name: "port and case", host: "88API.net:443", want: "https://88api.net"},
		{name: "subdomain", host: "api.88api.net", want: "https://88api.net"},
		{name: "trailing dot", host: "88api.net.", want: "https://88api.net"},
		{name: "lookalike", host: "evil88api.net", want: "https://88api.ai"},
		{name: "suffix attack", host: "88api.net.evil.com", want: "https://88api.ai"},
		{name: "other", host: "example.com", want: "https://88api.ai"},
		{name: "empty", host: "", want: "https://88api.ai"},
		{name: "disabled", host: "88api.net", env: "none", setEnv: true, want: "https://88api.ai"},
		{name: "custom", host: "www.example.org", env: "example.org", setEnv: true, want: "https://example.org"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setEnv {
				t.Setenv("SITE_LINK_HOSTS", tc.env)
			}
			if got := SiteAddressForHost(tc.host); got != tc.want {
				t.Fatalf("SiteAddressForHost(%q) = %q, want %q", tc.host, got, tc.want)
			}
		})
	}
}
