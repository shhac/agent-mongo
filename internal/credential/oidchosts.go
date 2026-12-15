package credential

import "github.com/shhac/agent-mongo/internal/config"

// DefaultAllowedHosts is the set of hosts an OIDC credential may send a token
// to when the credential does not name its own.
//
// It is the driver's own list (x/mongo/driver/auth/oidc.go), reused here for a
// reason the driver leaves open: the driver applies that list only to the human
// flow, so a machine flow will hand a platform identity token to whatever host
// the connection string names. agent-mongo lets an agent run `connection add`,
// so without this an injected connection pointing at an attacker-controlled
// listener would be given a live Kubernetes or Azure token.
var DefaultAllowedHosts = []string{
	"*.mongodb.net",
	"*.mongodb-qa.net",
	"*.mongodb-dev.net",
	"*.mongodbgov.net",
	"*.mongo.com",
	"localhost",
	"127.0.0.1",
	"::1",
}

// Whether a flow may replace its allowed-hosts list is recorded on the flow
// itself (flowHandler.mayWidenHosts), so registering a flow is one entry.
//
// The environment and file flows may: their token is already reachable by
// anything that can run agent-mongo — a projected Kubernetes token is a file on
// disk, an Azure or GCP identity is one metadata request away, and the file
// flow's token is a path the caller named. The allowlist is defence in depth
// there, and a self-hosted deployment is a real case that needs it. A flow
// holding a keychain-backed session is the opposite: that material is exactly
// what an agent cannot otherwise obtain, so its binding is not overridable.

// allowedHostsFor is the allowlist policy, kept separate from the check that
// applies it so the decision is visible and testable without a config or a URI.
func allowedHostsFor(flow *config.Flow) []string {
	if flow == nil || len(flow.AllowedHosts) == 0 {
		return DefaultAllowedHosts
	}
	if !FlowMayWidenHosts(flow.Type) {
		return DefaultAllowedHosts
	}
	return flow.AllowedHosts
}
