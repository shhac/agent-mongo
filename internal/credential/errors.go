package credential

import (
	"errors"
	"fmt"
	"time"

	oauthclient "github.com/shhac/lib-agent-oauth-client"
	out "github.com/shhac/lib-agent-output"

	"github.com/shhac/agent-mongo/internal/config"
)

// The failure modes a caller may need to tell apart. They are discriminated
// with errors.Is rather than by a parallel status field, so there is one
// channel to keep honest instead of two.
var (
	// ErrNotFound: no credential is stored under the alias.
	ErrNotFound = errors.New("credential not found")
	// ErrUnresolvable: the entry exists but its secret could not be read back.
	ErrUnresolvable = errors.New("credential secret unreadable")
	// ErrUnsupportedKind: the entry names a kind this build does not implement.
	ErrUnsupportedKind = errors.New("unsupported credential kind")
	// ErrInvalidFlow: an OIDC credential's flow recipe is missing or unusable.
	ErrInvalidFlow = errors.New("invalid credential flow")
	// ErrInsecureConnection: the endpoint would carry a token in cleartext.
	ErrInsecureConnection = errors.New("insecure connection for token auth")
	// ErrHostNotAllowed: the endpoint is outside the credential's allowlist.
	ErrHostNotAllowed = errors.New("host not allowed for this credential")
	// ErrTokenUnreadable: a token could not be read, or is not a JWT.
	ErrTokenUnreadable = errors.New("oidc token unreadable")
	// ErrTokenExpired: a token was read but has already expired.
	ErrTokenExpired = errors.New("oidc token expired")
	// ErrNotLoggedIn: a credential that keeps a session has none yet.
	ErrNotLoggedIn = errors.New("no session for this credential")
	// ErrSessionExpired: the session cannot be renewed without a person.
	ErrSessionExpired = errors.New("session expired")
	// ErrSessionHostMismatch: the session belongs to a different deployment.
	ErrSessionHostMismatch = errors.New("session bound to a different host")
	// ErrKeychainLocked: the OS keychain is locked, so a secret in it can be
	// neither read nor written without putting an unlock prompt in front of
	// someone.
	ErrKeychainLocked = errors.New("keychain locked")
	// ErrSessionChanged: the session was replaced or removed while it was
	// being refreshed, so the refresh result is discarded.
	ErrSessionChanged = errors.New("session changed during refresh")
	// ErrRefreshFailed: renewal failed for a reason a retry might fix.
	ErrRefreshFailed = errors.New("session refresh failed")
	// ErrInvalidAWSSource: an AWS credential's source is missing or unusable.
	ErrInvalidAWSSource = errors.New("invalid aws credential source")
	// ErrKeychainRequired: this secret is kept in the OS keychain or nowhere.
	ErrKeychainRequired = errors.New("keychain required")
	// ErrAWSVault: aws-vault could not be run, or did not produce credentials.
	ErrAWSVault = errors.New("aws-vault did not produce credentials")
	// ErrMechanismNeedsCredential: the connection string asks for a mechanism
	// that only a credential of the matching kind may drive.
	ErrMechanismNeedsCredential = errors.New("mechanism needs a matching credential")
)

// The family error contract puts the next command in `hint`, not in the
// message, and classifies who can act on it. Every fix here is one a person has
// to carry out at a terminal except NotFoundError, which an agent can resolve
// by picking one of the aliases the message already lists.
//
// The sentinel goes on via WithCause rather than %w: wrapping would append the
// sentinel's own text to the message an agent reads, and the message is the
// self-correcting half of the contract.

// NotFoundError is the shared self-correcting error for a missing credential
// reference (connection add/update validation, connect, and remove).
func NotFoundError(alias string) error {
	return notFoundError(alias, Aliases())
}

// notFoundError takes the alias list explicitly so a caller already holding the
// config lock can answer from its own snapshot rather than re-reading the file.
func notFoundError(alias string, available []string) error {
	return out.New(
		fmt.Sprintf("Credential %q not found. Available: %s",
			alias, config.JoinOrNone(available)),
		out.FixableByAgent,
	).WithCause(ErrNotFound).WithHint(
		"Pick one of the available aliases, or create it: agent-mongo credential add <alias> --form (or --username <user> --password <pass>)")
}

// UnresolvableError covers an entry whose keychain secret has gone missing —
// distinct from "not found", and fixed by re-adding rather than by picking a
// different alias. Human, because --form opens an OS dialog someone has to type
// into.
func UnresolvableError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q is keychain-backed but its secret could not be read", alias),
		out.FixableByHuman,
	).WithCause(ErrUnresolvable).WithHint(
		fmt.Sprintf("Re-add it: agent-mongo credential add %s --form", alias))
}

// UnsupportedKindError names a kind config.json asks for that this build does
// not implement — most likely a config written by a newer agent-mongo. Human,
// because the fix is installing a different binary.
func UnsupportedKindError(alias string, kind config.Kind) error {
	return out.New(
		fmt.Sprintf("Credential %q has unsupported kind %q. Supported: %s",
			alias, kind, config.JoinOrNone(SupportedKinds())),
		out.FixableByHuman,
	).WithCause(ErrUnsupportedKind).WithHint(
		"Upgrade agent-mongo to a build that implements this kind, or re-add the credential with a supported one.")
}

// MissingFlowError covers an OIDC credential with no flow at all — the whole of
// what such a credential is.
func MissingFlowError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q has no flow: an oidc credential needs to say how it obtains a session", alias),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(
		"Re-add it with a flow: agent-mongo credential add " + alias + " --oidc --environment k8s")
}

// UnsupportedFlowError names a flow this build does not implement — most likely
// a config written by a newer agent-mongo.
func UnsupportedFlowError(alias string, flowType config.FlowType) error {
	return out.New(
		fmt.Sprintf("Credential %q has unsupported flow type %q. Supported: %s",
			alias, flowType, config.JoinOrNone(SupportedFlowTypes())),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(
		"Upgrade agent-mongo to a build that implements this flow, or re-add the credential with a supported one.")
}

// UnknownEnvironmentError names a platform identity provider the driver has no
// implementation for.
func UnknownEnvironmentError(alias, environment string) error {
	return out.New(
		fmt.Sprintf("Credential %q names unknown environment %q. Valid: %s",
			alias, environment, config.JoinOrNone(environmentNames())),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(
		"Re-add it with a valid environment: agent-mongo credential add " + alias + " --oidc --environment k8s")
}

// MissingTokenResourceError covers an environment whose provider mints tokens
// for a named audience and was not given one.
func MissingTokenResourceError(alias, environment string) error {
	return out.New(
		fmt.Sprintf("Credential %q needs a token resource: the %s environment mints tokens for a named audience",
			alias, environment),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(fmt.Sprintf(
		"Re-add it with the audience: agent-mongo credential add %s --oidc --environment %s --token-resource <audience>",
		alias, environment))
}

// InsecureConnectionError covers an endpoint that would carry a bearer token in
// cleartext.
func InsecureConnectionError() error {
	return out.New(
		"This credential requires TLS: what it sends the server is a credential on the wire over a plaintext connection",
		out.FixableByHuman,
	).WithCause(ErrInsecureConnection).WithHint(
		"Use a mongodb+srv:// URI, or add tls=true to the connection string.")
}

// UnverifiedConnectionError covers an endpoint whose certificate would not be
// checked: encrypted, but to whoever answered.
func UnverifiedConnectionError() error {
	return out.New(
		"This credential requires a verified TLS connection: tlsInsecure turns certificate checking off, so the server could be anyone",
		out.FixableByHuman,
	).WithCause(ErrInsecureConnection).WithHint(
		"Remove tlsInsecure (or sslInsecure) from the connection string.")
}

// HostNotAllowedError covers an endpoint outside the credential's allowlist.
func HostNotAllowedError(host string, allowed []string) error {
	return out.New(
		fmt.Sprintf("Host %q is not in this credential's allowed hosts: %s",
			host, config.JoinOrNone(allowed)),
		out.FixableByHuman,
	).WithCause(ErrHostNotAllowed).WithHint(
		"Point the connection at an allowed host, or widen the credential deliberately: re-add it with --allowed-hosts <pattern>,<pattern>")
}

// MissingTokenPathError covers a file flow with no path to read.
func MissingTokenPathError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q has no token path: a file flow needs the file holding the token", alias),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(
		"Re-add it with the path: agent-mongo credential add " + alias + " --oidc --token-file /path/to/token")
}

// RelativeTokenPathError rejects a path that would resolve differently
// depending on where the command was run from.
func RelativeTokenPathError(alias, path string) error {
	return out.New(
		fmt.Sprintf("Credential %q has a relative token path %q: a saved credential is used from wherever the command runs", alias, path),
		out.FixableByHuman,
	).WithCause(ErrInvalidFlow).WithHint(
		"Re-add it with an absolute path: agent-mongo credential add " + alias + " --oidc --token-file /path/to/token")
}

// TokenFileError covers a token file that could not be read at authentication
// time — deleted, rotated away, or unreadable by this process.
func TokenFileError(path string, cause error) error {
	return out.New(
		fmt.Sprintf("Could not read the OIDC token file %q: %v", path, cause),
		out.FixableByHuman,
	).WithCause(ErrTokenUnreadable).WithHint(
		"Check the file exists and this process can read it; whatever issues the token may need to run again.")
}

// MalformedTokenError covers a token that is not a JWT, which is worth
// catching here because the server's rejection says only that authentication
// failed. source names where it came from, so the message reads correctly for a
// file and for a stored session alike.
func MalformedTokenError(source string) error {
	return out.New(
		fmt.Sprintf("The OIDC token in %s is not a JWT", source),
		out.FixableByHuman,
	).WithCause(ErrTokenUnreadable).WithHint(
		"It should be a single JSON Web Token: three dot-separated segments, nothing else.")
}

// ExpiredTokenError reports a token that has already expired, so the caller is
// told to refresh it rather than left to read a generic authentication failure.
func ExpiredTokenError(source string, expiry time.Time) error {
	return out.New(
		fmt.Sprintf("The OIDC token in %s expired at %s", source, expiry.UTC().Format(time.RFC3339)),
		out.FixableByHuman,
	).WithCause(ErrTokenExpired).WithHint(
		"Whatever issues this token needs to run again to refresh it.")
}

// FlowSuppliesNoTokenError covers asking for a token from a flow where the
// driver fetches it directly. It is a programming error rather than something a
// user can hit, and says so.
func FlowSuppliesNoTokenError(alias string, flowType config.FlowType) error {
	return out.New(
		fmt.Sprintf("Credential %q uses the %q flow, where the driver obtains the token itself", alias, flowType),
		out.FixableByAgent,
	).WithCause(ErrInvalidFlow).WithHint(
		"This flow needs no token from agent-mongo; nothing should be asking for one.")
}

// The device flow's failures. Each is fixable_by human because each ends at the
// same place: a person completing a login at a terminal. That classification is
// the signal an agent branches on — it can stop and say so rather than retrying
// something no retry will fix.

// NotLoggedInError covers a device credential that has never been logged in.
func NotLoggedInError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q has no session: nobody has logged in with it yet", alias),
		out.FixableByHuman,
	).WithCause(ErrNotLoggedIn).WithHint(
		"Log in: agent-mongo credential login " + alias)
}

// SessionExpiredError covers a session whose refresh token is gone or refused.
func SessionExpiredError(alias string) error {
	return out.New(
		fmt.Sprintf("The session for credential %q has expired and cannot be renewed", alias),
		out.FixableByHuman,
	).WithCause(ErrSessionExpired).WithHint(
		"Log in again: agent-mongo credential login " + alias)
}

// CorruptSessionError covers a stored session that will not parse — a
// hand-edited config, or a keychain entry from a different tool.
func CorruptSessionError(alias string) error {
	return out.New(
		fmt.Sprintf("The stored session for credential %q could not be read", alias),
		out.FixableByHuman,
	).WithCause(ErrSessionExpired).WithHint(
		"Log in again to replace it: agent-mongo credential login " + alias)
}

// SessionHostMismatchError refuses to present a session to a deployment it was
// not obtained for.
//
// The driver binds a token to nothing, and an agent can point a connection
// wherever it likes, so this is what makes keeping a session safe.
func SessionHostMismatchError(alias, boundTo, target string) error {
	return out.New(
		fmt.Sprintf("The session for credential %q was obtained for %q and will not be sent to %q",
			alias, boundTo, target),
		out.FixableByHuman,
	).WithCause(ErrSessionHostMismatch).WithHint(fmt.Sprintf(
		"Point the connection at %s, or log in again for this host: agent-mongo credential login %s --connection <alias>",
		boundTo, alias))
}

// RefreshFailedError covers a renewal that failed for a reason other than the
// refresh token being refused — the provider was unreachable, or answered with
// something unexpected.
func RefreshFailedError(alias string, cause error) error {
	return out.New(
		fmt.Sprintf("Could not renew the session for credential %q: %v", alias, cause),
		out.FixableByRetry,
	).WithCause(ErrRefreshFailed).WithHint(
		"The identity provider could not be reached or refused the renewal. Retry; if it persists, log in again: agent-mongo credential login " + alias)
}

// LoginFailedError wraps whatever went wrong during an interactive login,
// classified by whether trying again could help.
func LoginFailedError(cause error) error {
	switch {
	case errors.Is(cause, oauthclient.ErrDenied):
		return out.New(
			"The login was declined at the identity provider",
			out.FixableByHuman,
		).WithCause(cause).WithHint("Run the login again and approve the request.")
	case errors.Is(cause, oauthclient.ErrCodeExpired):
		return out.New(
			"The login code expired before it was entered",
			out.FixableByRetry,
		).WithCause(cause).WithHint("Run the login again and enter the code before it expires.")
	default:
		return out.New(
			fmt.Sprintf("The login could not be completed: %v", cause),
			out.FixableByRetry,
		).WithCause(cause).WithHint(
			"The identity provider could not be reached or refused the request. Check network access to it and try again.")
	}
}

// NoSessionToClearError covers logging out a credential that keeps no session.
func NoSessionToClearError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q keeps no session, so there is nothing to log out of", alias),
		out.FixableByAgent,
	).WithCause(ErrNotLoggedIn).WithHint(
		"Only an oidc credential on the device or browser flow, or an aws credential on the aws-vault source, holds a session. See: agent-mongo credential list")
}

// NoSessionToLogInError refuses a login for a credential no person logs in to:
// its token comes from the platform or a file, so there is nothing a login
// could store.
func NoSessionToLogInError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q does not take a login: it authenticates without a person", alias),
		out.FixableByAgent,
	).WithCause(ErrInvalidFlow).WithHint(
		"Only an oidc credential on the device or browser flow, or an aws credential on the aws-vault source, is logged in to. See: agent-mongo credential list")
}

// InvalidRedirectURIError covers a browser-flow redirect URI this process
// cannot listen on, or one an identity provider would not match.
func InvalidRedirectURIError(alias string, cause error) error {
	return out.New(
		fmt.Sprintf("Credential %q has an unusable redirect URI: %v", alias, cause),
		out.FixableByAgent,
	).WithCause(ErrInvalidFlow).WithHint(
		"Use the loopback URI registered with the identity provider, e.g. " + DefaultBrowserRedirectURI)
}

// LoginNotAttemptedError covers a login that connected and authenticated
// without the callback ever running — a deployment not configured for OIDC, or
// one that accepted the connection some other way.
func LoginNotAttemptedError() error {
	return out.New(
		"The deployment did not ask for an identity-provider login",
		out.FixableByHuman,
	).WithCause(ErrNotLoggedIn).WithHint(
		"Check the cluster has workforce identity federation configured, and that the connection points at it. OIDC needs MongoDB 7.0+ Enterprise or Atlas M10+.")
}

// KeychainLockedError refuses to read or write a keychain-held secret while the
// keychain is locked.
//
// Refusing is the point. Reading would prompt, and several prompts at once have
// wedged macOS's SecurityAgent; writing a fallback copy to config.json instead
// would quietly move a secret out of the keychain because it happened to be
// locked at that moment.
func KeychainLockedError(alias string) error {
	return out.New(
		fmt.Sprintf("The OS keychain is locked, so the secret for credential %q cannot be used", alias),
		out.FixableByHuman,
	).WithCause(ErrKeychainLocked).WithHint(
		"Unlock the login keychain (log in at the machine, or run: security unlock-keychain), then retry.")
}

// SessionChangedError covers a refresh whose result was thrown away because the
// stored session was replaced (a new login) or removed (a logout) meanwhile.
// Writing it would undo that change.
func SessionChangedError(alias string) error {
	return out.New(
		fmt.Sprintf("The session for credential %q changed while it was being renewed", alias),
		out.FixableByRetry,
	).WithCause(ErrSessionChanged).WithHint("Retry the command.")
}

// MissingAWSSourceError covers an AWS credential with no source at all.
func MissingAWSSourceError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q has no source: an aws credential needs to say where its keys come from", alias),
		out.FixableByHuman,
	).WithCause(ErrInvalidAWSSource).WithHint(
		"Re-add it: agent-mongo credential add " + alias + " --aws --aws-vault <profile>")
}

// UnsupportedAWSSourceError names a source this build does not implement.
func UnsupportedAWSSourceError(alias string, sourceType config.AWSSourceType) error {
	return out.New(
		fmt.Sprintf("Credential %q has unsupported aws source %q. Supported: %s",
			alias, sourceType, config.JoinOrNone(SupportedAWSSources())),
		out.FixableByHuman,
	).WithCause(ErrInvalidAWSSource).WithHint(
		"Upgrade agent-mongo to a build that implements this source, or re-add the credential with a supported one.")
}

// AWSSourceOptionError covers an option the chosen source has no use for.
func AWSSourceOptionError(alias, problem string) error {
	return out.New(
		fmt.Sprintf("Credential %q is misconfigured: %s", alias, problem),
		out.FixableByAgent,
	).WithCause(ErrInvalidAWSSource).WithHint(
		"Re-add it with either --aws alone, or --aws --aws-vault <profile>.")
}

// InvalidAWSProfileError covers a profile name that is empty or could be read
// as something other than a name.
func InvalidAWSProfileError(alias, profile string) error {
	return out.New(
		fmt.Sprintf("Credential %q names an unusable aws-vault profile %q", alias, profile),
		out.FixableByAgent,
	).WithCause(ErrInvalidAWSSource).WithHint(
		"Use the profile name as `aws-vault list` shows it: letters, digits and _ . @ + = : / - only, not starting with a dash.")
}

// InvalidAWSDurationError covers a session length STS would refuse.
func InvalidAWSDurationError(alias, duration string) error {
	return out.New(
		fmt.Sprintf("Credential %q asks for an unusable session duration %q", alias, duration),
		out.FixableByAgent,
	).WithCause(ErrInvalidAWSSource).WithHint(
		"Use a duration between 15m and 12h, such as 1h or 8h.")
}

// PlaintextAWSSessionError refuses an AWS session found outside the keychain.
func PlaintextAWSSessionError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q holds an AWS session in config.json, and one is only ever used from the OS keychain", alias),
		out.FixableByHuman,
	).WithCause(ErrKeychainRequired).WithHint(
		"Remove the session value from config.json, then log in: agent-mongo credential login " + alias)
}

// KeychainRequiredError covers a host with no usable OS keychain, for a secret
// that is not allowed to fall back to config.json.
func KeychainRequiredError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q needs the OS keychain: temporary AWS credentials are not written to config.json", alias),
		out.FixableByHuman,
	).WithCause(ErrKeychainRequired).WithHint(
		"Run on a host with a keychain (and without AGENT_MONGO_NO_KEYCHAIN). Where there is none, wrap the command instead: aws-vault exec <profile> -- agent-mongo ..., with a credential added by --aws alone.")
}

// SessionRecipeChangedError covers a session obtained before the credential was
// edited: the keys were issued for a different profile or a different set of
// hosts, and are not carried over.
func SessionRecipeChangedError(alias string) error {
	return out.New(
		fmt.Sprintf("Credential %q was changed after its last login, so that session is no longer used", alias),
		out.FixableByHuman,
	).WithCause(ErrNotLoggedIn).WithHint(
		"Log in again: agent-mongo credential login " + alias)
}

// SessionNotClearedError covers a logout that could not erase the session.
func SessionNotClearedError(alias string) error {
	return out.New(
		fmt.Sprintf("The session for credential %q could not be removed from the OS keychain", alias),
		out.FixableByHuman,
	).WithCause(ErrKeychainLocked).WithHint(
		"Unlock the keychain and run the logout again. Until then the session is still stored.")
}

// AWSVaultMissingError covers a host without aws-vault.
func AWSVaultMissingError() error {
	return out.New(
		"aws-vault is not installed, and this credential logs in through it",
		out.FixableByHuman,
	).WithCause(ErrAWSVault).WithHint(
		"Install it (brew install aws-vault) and add the profile, then log in again.")
}

// AWSVaultFailedError covers aws-vault exiting without credentials. Its own
// message went to the terminal as it ran; nothing it printed is repeated here.
func AWSVaultFailedError(profile string, exitCode int) error {
	return out.New(
		fmt.Sprintf("aws-vault could not export credentials for profile %q (exit %d)", profile, exitCode),
		out.FixableByHuman,
	).WithCause(ErrAWSVault).WithHint(
		"Its own message is above. Check that it works by itself: aws-vault exec " + profile + " -- aws sts get-caller-identity")
}

// AWSVaultOutputError covers output that is not usable temporary credentials.
// It says what was wrong and never what the output was.
func AWSVaultOutputError(profile, problem string) error {
	return out.New(
		fmt.Sprintf("aws-vault's output for profile %q could not be used: %s", profile, problem),
		out.FixableByHuman,
	).WithCause(ErrAWSVault).WithHint(
		"Check the profile yields temporary credentials: aws-vault exec " + profile + " -- aws sts get-caller-identity")
}

// NestedAWSVaultError covers a login started from inside an aws-vault subshell,
// where aws-vault refuses to run again.
func NestedAWSVaultError(alias string) error {
	return out.New(
		"This shell is already inside an aws-vault session, and aws-vault will not start another from it",
		out.FixableByHuman,
	).WithCause(ErrAWSVault).WithHint(
		"Run the login from a shell outside aws-vault: agent-mongo credential login " + alias)
}

// MechanismNeedsCredentialError covers a connection string that names a
// mechanism whose endpoint rules live on a credential kind, used without one.
func MechanismNeedsCredentialError(mechanism string, kind config.Kind) error {
	return out.New(
		fmt.Sprintf("This connection string asks for %s, which is only used through a credential of kind %q", mechanism, kind),
		out.FixableByAgent,
	).WithCause(ErrMechanismNeedsCredential).WithHint(fmt.Sprintf(
		"Add one (agent-mongo credential add <name> --%s ...), attach it with --credential <name>, and drop authMechanism from the connection string. See: agent-mongo credential usage",
		kind))
}
