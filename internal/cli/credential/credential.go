// Package credential implements `agent-mongo credential` — stored credential
// management with LLM-safe --form secret entry via a native OS dialog.
package credential

import (
	"github.com/spf13/cobra"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/output"
)

// Register builds the credential group.
func Register(root *cobra.Command, globals func() *shared.GlobalFlags) {
	cmd := &cobra.Command{Use: "credential", Short: "Manage stored credentials"}
	registerAdd(cmd)
	registerRemove(cmd)
	registerList(cmd)
	registerLogout(cmd)
	registerLogin(cmd, globals)
	shared.RegisterUsage(cmd, "credential", usageText)
	root.AddCommand(cmd)
}

func registerRemove(parent *cobra.Command) {
	var force bool

	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a stored credential",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if !force {
				if err := credstore.Remove(name); err != nil {
					return err
				}
				return output.PrintRaw(map[string]any{"ok": true, "removed": name})
			}

			detached, err := credstore.RemoveAndDetach(name)
			if err != nil {
				return err
			}
			result := map[string]any{"ok": true, "removed": name}
			if len(detached) > 0 {
				result["clearedFrom"] = detached
			}
			return output.PrintRaw(result)
		},
	}

	cmd.Flags().BoolVar(&force, "force", false,
		"Remove even if referenced by connections (clears their credential refs)")
	parent.AddCommand(cmd)
}

const usageText = `credential — Manage stored credentials for MongoDB authentication

COMMANDS:
  credential add <name> --form   (recommended)
    Store a named credential (overwrites if name already exists), prompting
    for any missing --username / --password via a native OS dialog. The
    agent never sees the secret — input goes directly into the OS dialog.
    Fails with fixable_by=human if no GUI is available (e.g. SSH session);
    fixable_by=retry if the user cancels the dialog.
    Credentials are referenced by connections via --credential.

  credential add <name> --username <user> --password <pass>
    Same, fully non-interactive. Prefer --form: flag values land in shell
    history and agent context.

  credential add <name> --oidc --environment k8s|azure|gcp
    Store an OIDC credential: authentication goes through an identity
    provider, so no password is stored anywhere. The driver reads the
    identity the platform already gave this process — a projected Kubernetes
    service-account token (k8s, which also covers EKS/IRSA, AKS and GKE), an
    Azure managed identity (azure), or a GCE service account (gcp).
    --token-resource <audience> is required for azure and gcp.
    --client-id <id> selects the managed identity on azure.
    --allowed-hosts <a>,<b> limits where the token may be sent; the default
    is MongoDB-owned domains and loopback. Widen it only for a self-hosted
    deployment, and only deliberately: a connection pointing somewhere else
    would otherwise be handed a live platform token.
    OIDC connections must use TLS (mongodb+srv:// or tls=true).
    Requires MongoDB 7.0+ Enterprise or Atlas M10+.

  credential add <name> --oidc --token-file <absolute path>
    Store an OIDC credential that reads a token another tool already wrote
    to disk — az, gcloud, a sidecar, or any platform the driver has no
    built-in provider for. The file is read each time the credential
    authenticates, so a rotated token is picked up without re-adding
    anything, and a token that is missing, malformed or already expired is
    reported as such rather than as a generic authentication failure.
    Takes --allowed-hosts like the environment flow.

  credential add <name> --oidc --device
    Store an OIDC credential a person logs in to: workforce identity
    federation. Nothing is stored until someone runs "credential login",
    which asks the deployment which identity provider guards it, shows a
    short code to enter, and keeps the resulting session in the OS keychain.
    Ordinary commands renew that session silently; a person is needed again
    only when the refresh token expires or is revoked, which is weeks rather
    than invocations.
    The issuer is never stored in config: the deployment is the authority on
    it, so a hand-edited config cannot point the login elsewhere. The session
    is bound to the hosts it was obtained for and is not sent anywhere else,
    and --allowed-hosts is refused for this flow for the same reason.

  credential add <name> --oidc --browser [--redirect-uri <uri>]
    The same as --device, for an identity provider that offers no device
    grant (JumpCloud, for one), and the flow MongoDB recommends where there
    is a browser: the login opens a browser on this machine and the provider
    redirects back to a loopback listener (authorization code + PKCE). The
    redirect defaults to http://localhost:27097/redirect, the URI MongoDB's
    workforce federation guide registers; --redirect-uri names another
    loopback one, exactly as registered with the identity provider. The
    session is kept, renewed and bound exactly as for --device.

  credential add <name> --aws --aws-vault <profile> [--duration <d>]
    Store an AWS IAM credential (MONGODB-AWS) that a person logs in to through
    aws-vault. Nothing is stored until someone runs "credential login", which
    runs "aws-vault export" for that profile at the terminal — so its MFA, SSO
    or keychain prompt works — and keeps the temporary keys it returns in the
    OS keychain. Ordinary commands then use those keys without running
    aws-vault, until they expire; after that a person logs in again. There is
    no silent renewal: aws-vault cannot be asked for credentials on condition
    that it does not prompt.
    --duration asks aws-vault for a session of that length (15m to 12h,
    default its own 1h); the role's maximum session duration still caps it.
    The keys are never written to config.json: with no usable keychain the
    login is refused. The session records the profile and allowed hosts it was
    obtained under, and is dropped if either is changed afterwards.
    The database user is the IAM role or user ARN, created in Atlas with the
    AWS IAM authentication method. The connection string needs no
    authMechanism or authSource.
    Requires aws-vault on PATH, and Atlas or MongoDB Enterprise.

  credential add <name> --aws
    The same mechanism, on whatever AWS identity the process already has: the
    driver reads AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY / AWS_SESSION_TOKEN,
    then a web identity token file (EKS/IRSA), then the ECS and EC2 metadata
    endpoints. Nothing is stored and there is no login. For workloads on AWS,
    and for wrapping by hand: aws-vault exec <profile> -- agent-mongo ...

  Both AWS forms take --allowed-hosts <a>,<b>. The default is Atlas
  (*.mongodb.net, *.mongodbgov.net) and nothing else, and the connection must
  use TLS with certificate verification on: the mechanism hands the server a
  signed AWS request that a hostile server could relay to a real cluster.

  credential login <name> [-c <alias>] [--no-browser]
    Log in an --aws --aws-vault credential: runs aws-vault, needs no
    connection, and reports when the session expires.
    Log in an --oidc --device or --browser credential against its deployment.
    For --device, prints the code and verification URL as a {"notice": ...}
    on stderr; the person can complete it on any device. For --browser, opens
    a browser (unless --no-browser) and prints the URL the same way; the
    login must be completed on this machine. -c/--connection is needed only
    when several connections use the credential.
    Excluded from the MCP server, so completing an access window stays a
    deliberate act at a terminal.

  credential logout <name>
    End the session, keep the credential. What to run to stop access without
    unpicking configuration that connections still reference.

  credential remove <name>
    Remove a stored credential. Fails if any connection references it.
    --force removes anyway and clears credential refs from those connections.

  credential list
    List all stored credentials (passwords always redacted).
    Shows each credential's kind, which connections reference it, and for
    oidc credentials the flow, environment and any allowed-hosts override.
    A device or browser credential also reports whether it is logged in, the
    host its session is bound to, and when that session expires. Never any
    token. An aws credential shows its source, profile and duration, and for
    the aws-vault source whether it is logged in and when that expires.

WORKFLOW:
  1. Store credential:   agent-mongo credential add acme --form
  2. Add connections:    agent-mongo connection add prod <uri> --credential acme
                         agent-mongo connection add staging <uri> --credential acme
  3. Rotate password:    agent-mongo credential add acme --form
     All connections referencing "acme" pick up the new password automatically.

KINDS:
  scram  username + password (the default; an absent kind reads as scram)
  oidc   MONGODB-OIDC via an identity provider; holds a flow, not a secret
         flows: environment (platform identity), file (a token on disk),
                device / browser (a person logs in; the session is kept
                and renewed)
  aws    MONGODB-AWS via AWS IAM; holds a source, not a secret
         sources: aws-vault (a person logs in; temporary keys are kept in
                  the keychain until they expire, and not renewed)
                  environment (the identity the process already has)

RESOLUTION: When a connection references a credential, auth is passed to the MongoDB
driver. A scram credential supplies the username and password, keeping whatever
authSource and authMechanism the URI asked for. An oidc credential supplies the
flow and the driver obtains the token itself. An aws credential supplies the
mechanism, $external and, for the aws-vault source, the stored keys.
Connections without a credential use the URI as-is, except that a URI naming
MONGODB-OIDC or MONGODB-AWS is refused: those mechanisms are only used through
a credential of their kind, which is where their endpoint rules live.

KEYCHAIN: Credentials are stored in the OS keychain when available (macOS
  Keychain, Linux Secret Service, Windows Credential Manager); otherwise they
  fall back to plaintext config. ` + "`credential list`" + ` shows the storage
  source ("keychain" or "config") per credential.
  Plaintext credentials (from older versions or keychain-less hosts) are
  upgraded to the keychain automatically the first time they are used on a
  host with a usable keychain (a {"notice": ...} line on stderr reports it).
  An AWS session is the exception: keychain or nothing.

CONFIG: ~/.config/agent-mongo/config.json (respects XDG_CONFIG_HOME)`
