package credential

// Where a credential may authenticate. The policy is shared by every kind that
// declares an allowlist in the kinds table; which hosts are on the list is the
// kind's own business (oidchosts.go, aws.go).

import (
	"regexp"
	"strings"

	"github.com/shhac/agent-mongo/internal/mongouri"
)

// requireTrustedEndpoint is the endpoint policy every kind that sends the
// server something worth stealing shares: it refuses a plaintext connection,
// one whose certificate goes unchecked, and any host outside the allowlist.
func requireTrustedEndpoint(allowed []string, uri string) error {
	if !mongouri.IsTLS(uri) {
		return InsecureConnectionError()
	}
	if !mongouri.VerifiesTLS(uri) {
		return UnverifiedConnectionError()
	}
	// Every seed, not the first: the driver authenticates to each host it is
	// given, so one allowed host at the front would carry the token to the rest.
	hosts := mongouri.ParseHostsFromURI(uri)
	if len(hosts) == 0 {
		return HostNotAllowedError("", allowed)
	}
	for _, host := range hosts {
		if !hostAllowed(host, allowed) {
			return HostNotAllowedError(host, allowed)
		}
	}
	return nil
}

// hostAllowed matches a host against glob patterns.
//
// An empty host denies: a URI whose hosts cannot be determined is exactly the
// one a token must not be sent to.
func hostAllowed(host string, patterns []string) bool {
	if host == "" {
		return false
	}
	// A fully-qualified name may carry a trailing dot; it names the same host.
	host = strings.TrimSuffix(host, ".")
	for _, pattern := range patterns {
		re, err := compileHostPattern(pattern)
		if err != nil {
			continue // a pattern that will not compile matches nothing
		}
		if re.MatchString(host) {
			return true
		}
	}
	return false
}

// compileHostPattern turns a glob into an anchored regexp, the same way the
// driver does for ALLOWED_HOSTS (x/mongo/driver/auth/oidc.go): "." is a literal
// dot and "*" matches any run of characters. Matching is case-insensitive
// because DNS is — the driver's own patterns are not, but it applies its list
// only to the human flow, and here it is the whole contract.
func compileHostPattern(pattern string) (*regexp.Regexp, error) {
	escaped := strings.ReplaceAll(pattern, ".", "[.]")
	escaped = strings.ReplaceAll(escaped, "*", ".*")
	return regexp.Compile("(?i)^" + escaped + "$")
}
