package config

// Kind names the MongoDB authentication mechanism a credential drives. An
// empty Kind reads as KindSCRAM, so configs written before kinds existed keep
// working and are never rewritten just to gain the field.
type Kind string

const (
	KindSCRAM Kind = "scram"
	KindOIDC  Kind = "oidc"
	KindAWS   Kind = "aws"
)

// AWSSourceType names where an AWS credential's signing keys come from.
type AWSSourceType string

const (
	// AWSSourceEnvironment: the driver reads whatever identity this process
	// already has — AWS_* variables, a web identity token file, the ECS or EC2
	// metadata endpoint. Nothing is stored.
	AWSSourceEnvironment AWSSourceType = "environment"
	// AWSSourceVault: a person logs in through aws-vault, and agent-mongo keeps
	// the temporary credentials it exported until they expire.
	AWSSourceVault AWSSourceType = "aws-vault"
)

// AWSSource is the whole of an AWS credential's configuration: how the signing
// keys for MONGODB-AWS are obtained. It never holds the keys themselves.
type AWSSource struct {
	Type AWSSourceType `json:"type"`
	// Profile is the aws-vault profile to export, for AWSSourceVault.
	Profile string `json:"profile,omitempty"`
	// Duration is the session length asked of aws-vault, as a Go duration
	// ("1h", "8h"). Empty leaves aws-vault's own default. The role's maximum
	// session length still caps it.
	Duration string `json:"duration,omitempty"`
	// AllowedHosts limits the hosts this credential may authenticate to.
	// Empty means the built-in default; see credential.DefaultAWSAllowedHosts.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
}

// FlowType names how an OIDC credential obtains a session.
type FlowType string

const (
	// FlowEnvironment: the driver reads the identity the platform already
	// gave this process — a projected Kubernetes service-account token, an
	// Azure managed identity, a GCE service account. Nothing is stored and
	// nothing expires from agent-mongo's point of view.
	FlowEnvironment FlowType = "environment"
	// FlowFile: a token some other tool already wrote to disk. Covers the
	// platforms the driver has no built-in provider for, and lets whatever
	// already holds an identity (az, gcloud, a sidecar) do the issuing.
	FlowFile FlowType = "file"
	// FlowDevice: a person logs in against the identity provider with RFC 8628
	// device code, and agent-mongo keeps the resulting session. The only flow
	// where agent-mongo holds material of its own, and the only one that can
	// require a human before a query will run.
	FlowDevice FlowType = "device"
	// FlowBrowser: a person logs in in a browser with the authorization code
	// grant and PKCE, redirected back to a loopback listener, and agent-mongo
	// keeps the resulting session exactly as it does for FlowDevice. The flow
	// for identity providers that offer no device grant (JumpCloud among
	// them), and the one MongoDB recommends for hosts with a browser.
	FlowBrowser FlowType = "browser"
)

// Environment values the driver implements for FlowEnvironment.
const (
	EnvironmentK8s   = "k8s"
	EnvironmentAzure = "azure"
	EnvironmentGCP   = "gcp"
)

// Flow is how an OIDC credential gets a session, and how it gets a new one
// when that expires. It is the whole of an OIDC credential's configuration:
// there is no secret to store for the flows that read an ambient identity.
type Flow struct {
	Type FlowType `json:"type"`
	// Environment selects the platform identity provider for FlowEnvironment.
	Environment string `json:"environment,omitempty"`
	// TokenResource is the audience the token is minted for. Required by the
	// driver for the azure and gcp environments.
	TokenResource string `json:"token_resource,omitempty"`
	// ClientID identifies which managed identity to use on azure. Ignored by
	// the gcp and k8s providers.
	ClientID string `json:"client_id,omitempty"`
	// Path is the file holding the token, for FlowFile. Absolute, because a
	// CLI is run from wherever the caller happens to be.
	Path string `json:"path,omitempty"`
	// RedirectURI is the loopback redirect registered with the identity
	// provider, for FlowBrowser. Empty means MongoDB's documented default,
	// http://localhost:27097/redirect.
	RedirectURI string `json:"redirect_uri,omitempty"`
	// AllowedHosts limits the hosts this credential's token may be sent to.
	// Empty means the built-in default; see credential.DefaultAllowedHosts.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
}

type Credential struct {
	Kind     Kind   `json:"kind,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Flow     *Flow  `json:"flow,omitempty"`
	// AWS says where an aws credential's signing keys come from.
	AWS *AWSSource `json:"aws,omitempty"`
	// Session is the stored session, as JSON: an OIDC device- or browser-flow
	// session, or the temporary keys of an aws-vault login. Holds the keychain
	// sentinel whenever a keychain is available, which is the normal case; an
	// AWS session is kept nowhere else.
	Session string `json:"session,omitempty"`
}

// ResolvedKind is the only reader of Kind: it supplies the SCRAM default so no
// caller has to remember that an absent kind is not an invalid one.
func (c Credential) ResolvedKind() Kind {
	if c.Kind == "" {
		return KindSCRAM
	}
	return c.Kind
}

// SetCredential stores an entry, creating the map when this is the first one.
//
// A mutator on *Config rather than a top-level helper, because a caller that
// keeps secrets in the OS keychain has to do this inside the same critical
// section as its keychain writes.
func (c *Config) SetCredential(alias string, cred Credential) {
	if c.Credentials == nil {
		c.Credentials = map[string]Credential{}
	}
	c.Credentials[alias] = cred
}
