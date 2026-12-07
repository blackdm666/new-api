package service

import (
	"context"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/setting/system_setting"
)

type requestHostContextKey struct{}

// WithRequestHost records the request host so links built deeper in the call
// (task result URLs) can follow the domain the customer called.
func WithRequestHost(ctx context.Context, host string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestHostContextKey{}, host)
}

// RequestLinkURL is RequestLinkURLForHost with the host stored by
// WithRequestHost; without one the link is returned unchanged.
func RequestLinkURL(ctx context.Context, raw string) string {
	if ctx == nil {
		return raw
	}
	host, _ := ctx.Value(requestHostContextKey{}).(string)
	return RequestLinkURLForHost(host, raw)
}

// RequestLinkURLForHost moves a link built on ServerAddress or
// TaskPublicAddress to the request's own host when that host is a site domain
// or one of its subdomains (api.88api.net stays api.88api.net). Other links
// and other hosts are returned unchanged.
func RequestLinkURLForHost(host, raw string) string {
	origin, ok := system_setting.RequestHostAddress(host)
	if !ok || raw == "" {
		return raw
	}
	for _, base := range []string{system_setting.TaskPublicAddress, system_setting.ServerAddress} {
		base = strings.TrimRight(strings.TrimSpace(base), "/")
		if base == "" {
			continue
		}
		parsed, err := url.Parse(base)
		if err != nil || parsed.Host == "" || (parsed.Path != "" && parsed.Path != "/") {
			continue
		}
		if strings.HasPrefix(raw, base+"/") {
			return origin + raw[len(base):]
		}
	}
	return raw
}
