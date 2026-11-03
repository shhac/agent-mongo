package credential

import (
	"context"
	"path/filepath"

	oauthclient "github.com/shhac/lib-agent-oauth-client"

	"github.com/shhac/agent-mongo/internal/config"
)

// flowHandler is what an OIDC flow supplies. One entry in the flows table is
// the single place a flow is registered — the same reason the kinds table
// exists, applied one level down, after the flow's policy and its validation
// briefly lived in two separate maps.
type flowHandler struct {
	// validate rejects a recipe this build cannot drive.
	validate func(alias string, flow *config.Flow) error
	// mayWidenHosts says whether an operator may replace this flow's
	// allowed-hosts list. See the reasoning above allowedHostsFor in oidchosts.go.
	mayWidenHosts bool
	// token fetches the access token when agent-mongo is the one holding it.
	// Nil when the driver obtains the token itself, as it does for the
	// platform-identity flows.
	//
	// It takes the whole credential because a flow may keep material outside
	// the recipe, and the target host because a stored session is bound to the
	// deployment it was obtained for.
	token func(ctx context.Context, alias string, cred config.Credential, host string) (string, error)
	// keepsSession marks the flows a person logs in to, whose session
	// agent-mongo stores, renews, and can be logged out of.
	keepsSession bool
}

var flows = map[config.FlowType]flowHandler{
	config.FlowEnvironment: {
		validate:      validateEnvironmentFlow,
		mayWidenHosts: true,
	},
	config.FlowFile: {
		validate:      validateFileFlow,
		mayWidenHosts: true,
		token:         readFileFlowToken,
	},
	config.FlowDevice: {
		validate: validateDeviceFlow,
		// Deliberately absent from the widen set: this flow's refresh token
		// lives in the keychain, which is exactly the material an agent cannot
		// otherwise obtain, so its binding is not overridable.
		token:        sessionFlowToken,
		keepsSession: true,
	},
	config.FlowBrowser: {
		validate: validateBrowserFlow,
		// Not widenable, for the same reason as the device flow: the session
		// it keeps is material an agent cannot otherwise reach.
		token:        sessionFlowToken,
		keepsSession: true,
	},
}

func flowHandlerFor(flowType config.FlowType) (flowHandler, bool) {
	h, ok := flows[flowType]
	return h, ok
}

// SupportedFlowTypes lists the flows this build implements.
func SupportedFlowTypes() []string { return sortedNames(flows) }

// ValidateFlow checks a flow recipe is one this build can actually drive,
// naming the valid values so a caller can correct itself.
func ValidateFlow(alias string, flow *config.Flow) error {
	if flow == nil {
		return MissingFlowError(alias)
	}
	h, ok := flowHandlerFor(flow.Type)
	if !ok {
		return UnsupportedFlowError(alias, flow.Type)
	}
	return h.validate(alias, flow)
}

// FlowMayWidenHosts reports whether an operator may replace this flow's
// allowed-hosts list, so the CLI can refuse the flag rather than storing a
// value the policy will ignore.
func FlowMayWidenHosts(flowType config.FlowType) bool {
	h, ok := flowHandlerFor(flowType)
	return ok && h.mayWidenHosts
}

// oidcEnvironment is one platform identity provider the driver implements.
// Whether it needs an audience lives beside its name so adding one cannot
// silently skip the check.
type oidcEnvironment struct {
	name          string
	needsResource bool
}

var oidcEnvironments = []oidcEnvironment{
	{name: config.EnvironmentK8s},
	{name: config.EnvironmentAzure, needsResource: true},
	{name: config.EnvironmentGCP, needsResource: true},
}

func environmentNames() []string {
	names := make([]string, 0, len(oidcEnvironments))
	for _, env := range oidcEnvironments {
		names = append(names, env.name)
	}
	return names
}

func validateEnvironmentFlow(alias string, flow *config.Flow) error {
	for _, env := range oidcEnvironments {
		if env.name != flow.Environment {
			continue
		}
		if env.needsResource && flow.TokenResource == "" {
			return MissingTokenResourceError(alias, env.name)
		}
		return nil
	}
	return UnknownEnvironmentError(alias, flow.Environment)
}

// validateFileFlow checks the token path is one this process can act on. The
// file itself is not read here: it is read at authentication time so a rotated
// token is picked up, and a missing file then is an auth failure with its own
// error rather than a reason to refuse to store the credential.
func validateFileFlow(alias string, flow *config.Flow) error {
	if flow.Path == "" {
		return MissingTokenPathError(alias)
	}
	if !filepath.IsAbs(flow.Path) {
		return RelativeTokenPathError(alias, flow.Path)
	}
	return nil
}

func readFileFlowToken(
	_ context.Context, _ string, cred config.Credential, _ string,
) (string, error) {
	return ReadTokenFile(cred.Flow.Path)
}

// DefaultBrowserRedirectURI is the redirect MongoDB's workforce identity
// federation guide has administrators register for a native client, so a
// browser login works against an IdP app set up for mongosh or Compass.
const DefaultBrowserRedirectURI = "http://localhost:27097/redirect"

// browserRedirect is the loopback redirect a browser-flow credential logs in
// with.
func browserRedirect(flow *config.Flow) string {
	if flow == nil || flow.RedirectURI == "" {
		return DefaultBrowserRedirectURI
	}
	return flow.RedirectURI
}

// validateBrowserFlow checks the redirect URI is a loopback one this process
// can listen on. Like the device flow it stores no issuer or client id: the
// deployment supplies both at login.
func validateBrowserFlow(alias string, flow *config.Flow) error {
	if _, err := oauthclient.ParseLoopbackRedirect(browserRedirect(flow)); err != nil {
		return InvalidRedirectURIError(alias, err)
	}
	return nil
}

// validateDeviceFlow has nothing to check. The flow stores no issuer and no
// client id on purpose: the server supplies both at login, so a hand-edited
// config cannot point the login at a different identity provider.
func validateDeviceFlow(string, *config.Flow) error { return nil }
