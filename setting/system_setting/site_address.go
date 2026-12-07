package system_setting

import (
	"net"
	"os"
	"strings"
)

// defaultSiteLinkHosts lists the site domains that customer-facing links may
// follow. 88api.ai is the main domain and 88api.net the mainland direct
// domain; both serve the same console.
const defaultSiteLinkHosts = "88api.ai,88api.net"

// siteLinkHosts can be overridden with SITE_LINK_HOSTS (comma separated); set
// it to "none" to always use ServerAddress.
func siteLinkHosts() []string {
	raw, ok := os.LookupEnv("SITE_LINK_HOSTS")
	if !ok {
		raw = defaultSiteLinkHosts
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "none") {
		return nil
	}
	hosts := []string{}
	for _, h := range strings.Split(raw, ",") {
		if h = strings.ToLower(strings.Trim(strings.TrimSpace(h), ".")); h != "" {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// SiteAddressForHost returns the site address for links a customer triggers
// from a request (payment return pages, password reset and verification
// emails). When the request host is one of the site domains or a subdomain of
// one, the link uses that site domain over https; otherwise ServerAddress.
// Background jobs have no request and should keep using ServerAddress.
func SiteAddressForHost(host string) string {
	if _, site, ok := siteLinkHost(host); ok {
		return "https://" + site
	}
	return strings.TrimRight(strings.TrimSpace(ServerAddress), "/")
}

// RequestHostAddress returns https://<host> when host is a site domain or a
// subdomain of one (for example https://api.88api.net), keeping the
// subdomain; ok is false for any other host.
func RequestHostAddress(host string) (string, bool) {
	normalized, _, ok := siteLinkHost(host)
	if !ok {
		return "", false
	}
	return "https://" + normalized, true
}

// siteLinkHost normalizes host (lower case, no port, no trailing dot) and
// reports the site domain it belongs to.
func siteLinkHost(host string) (normalized string, site string, ok bool) {
	host = strings.ToLower(strings.TrimSpace(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" {
		return "", "", false
	}
	for _, s := range siteLinkHosts() {
		if host == s || strings.HasSuffix(host, "."+s) {
			return host, s, true
		}
	}
	return "", "", false
}
