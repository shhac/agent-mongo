package credential

import (
	"github.com/spf13/cobra"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/output"
)

// awsSourceFromFlags builds the source the flags describe. --aws-vault picks
// the source that keeps a session; --aws alone is the identity the process
// already has.
func awsSourceFromFlags(flags addFlags) *config.AWSSource {
	source := &config.AWSSource{
		Type:         config.AWSSourceEnvironment,
		Duration:     flags.duration,
		AllowedHosts: flags.allowedHosts,
	}
	if flags.awsVault != "" {
		source.Type = config.AWSSourceVault
		source.Profile = flags.awsVault
	}
	return source
}

// addAWS stores a source recipe. Nothing secret is written: the keys arrive
// with "credential login", or never, for the environment source.
//
// The recipe is validated by Store before anything is written, so a --duration
// given without --aws-vault is refused there rather than stored and ignored.
func addAWS(name string, flags addFlags) error {
	source := awsSourceFromFlags(flags)
	entry := config.Credential{Kind: config.KindAWS, AWS: source}
	storage, err := credstore.Store(name, entry)
	if err != nil {
		return err
	}

	result := map[string]any{
		"ok":         true,
		"credential": name,
		"kind":       string(config.KindAWS),
		"source":     string(source.Type),
		"storage":    storage,
		"hint": "Use with: agent-mongo connection add <alias> <uri> --credential " + name +
			" (the URI needs no authMechanism; it must use TLS)",
	}
	if credstore.KeepsSession(entry) {
		result["profile"] = source.Profile
		result["hint"] = "Log in before querying: agent-mongo credential login " + name
	}
	return output.PrintRaw(result)
}

// loginAWS logs in through the credential's source. Unlike an OIDC login it
// needs no connection: the keys come from AWS, not from the deployment.
func loginAWS(cmd *cobra.Command, alias string) error {
	info, err := credstore.LoginAWS(cmd.Context(), alias)
	if err != nil {
		return err
	}
	return output.PrintRaw(awsLoginReceipt(alias, info))
}

// awsLoginReceipt is what a completed AWS login reports. Pure, like
// loginReceipt, so the shape can be asserted without aws-vault or a keychain.
func awsLoginReceipt(alias string, info credstore.SessionInfo) map[string]any {
	return map[string]any{
		"ok":         true,
		"credential": alias,
		"storage":    credstore.StorageKeychain,
		"expiresAt":  shared.FormatExpiry(info.ExpiresAt),
	}
}

// addAWSFields describes an AWS credential's source for `credential list`.
func addAWSFields(item map[string]any, name string, entry config.Credential) {
	source := entry.AWS
	if source == nil {
		return
	}
	item["source"] = string(source.Type)
	item["profile"] = source.Profile
	item["duration"] = source.Duration
	item["allowedHosts"] = source.AllowedHosts
	if credstore.KeepsSession(entry) {
		addSessionState(item, name, entry)
	}
}
