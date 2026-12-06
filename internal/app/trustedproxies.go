package app

import (
	"fmt"
	"net/netip"

	"github.com/loomarr/loomarr/internal/platform/httpx"
	"github.com/loomarr/loomarr/internal/platform/settings"
)

// trustedProxies resolves `security.trusted_proxies` into the ranges the API honors forwarding
// headers from.
func trustedProxies(set resolved) ([]netip.Prefix, error) {
	key := settings.SecurityTrustedProxies.Key()
	prefixes, err := httpx.ParseProxyPrefixes(settings.SecurityTrustedProxies.Get(set))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return prefixes, nil
}
