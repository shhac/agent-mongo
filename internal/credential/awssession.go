package credential

// What an aws-vault login leaves behind, and how it gets there.
//
// There is no renewal here, unlike the OIDC session. aws-vault has no way to be
// asked for credentials on the condition that it does not prompt, so a query
// never runs it: a session is used until it expires, and then a person logs in
// again.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/shhac/agent-mongo/internal/config"
)

// AWSSession is the temporary credentials of one aws-vault login.
//
// Profile and AllowedHosts record the recipe the login was made under. The keys
// are general AWS credentials, so what stops a later edit to the credential
// from pointing them somewhere new is that they stop being usable when the
// recipe they were obtained for changes.
type AWSSession struct {
	AWSKeys
	ExpiresAt    time.Time `json:"expires_at"`
	Profile      string    `json:"profile"`
	AllowedHosts []string  `json:"allowed_hosts"`
}

// AWSKeys is the signing material the driver needs for one connection. Its
// fields sit flat in a stored session.
type AWSKeys struct {
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token"`
}

// awsExpiryLeeway is how long before expiry a session is treated as spent, so
// keys are not handed to a connection they will run out on mid-handshake.
const awsExpiryLeeway = time.Minute

func (k AWSKeys) complete() bool {
	return k.AccessKeyID != "" && k.SecretAccessKey != "" && k.SessionToken != ""
}

func (s AWSSession) expired() bool {
	return !now().Add(awsExpiryLeeway).Before(s.ExpiresAt)
}

// matches reports whether the session was obtained under this recipe.
func (s AWSSession) matches(source config.AWSSource) bool {
	return s.Profile == source.Profile && slices.Equal(s.AllowedHosts, awsAllowedHosts(&source))
}

// obtainedFor reports whether the session belongs to this entry as it now
// stands: still an AWS credential a person logs in to, on the same recipe.
func (s AWSSession) obtainedFor(entry config.Credential) bool {
	return awsKeepsSession(entry) && s.matches(*entry.AWS)
}

func decodeAWSSession(alias, raw string) (AWSSession, error) {
	if raw == "" {
		return AWSSession{}, NotLoggedInError(alias)
	}
	var session AWSSession
	if err := json.Unmarshal([]byte(raw), &session); err != nil || !session.complete() {
		return AWSSession{}, CorruptSessionError(alias)
	}
	return session, nil
}

// AWSKeys returns the keys to authenticate with, and whether there are any.
//
// False with a nil error is the environment source: the driver finds the keys
// itself. Every other outcome is decided here, before a connection exists,
// because the driver treats a custom provider as one link in a chain — a
// provider that fails falls through to whatever identity the environment
// happens to hold, and the query would run as someone else.
func (r Resolution) AWSKeys() (AWSKeys, bool, error) {
	source, err := r.AWSSource()
	if err != nil {
		return AWSKeys{}, false, err
	}
	if !awsKeepsSession(r.Credential) {
		return AWSKeys{}, false, nil
	}
	session, err := r.awsSession(source)
	if err != nil {
		return AWSKeys{}, false, err
	}
	return session.AWSKeys, true, nil
}

// awsSession is the stored session, refused unless it can be used right now.
func (r Resolution) awsSession(source config.AWSSource) (AWSSession, error) {
	session, err := decodeAWSSession(r.Alias, r.Credential.Session)
	if err != nil {
		return AWSSession{}, err
	}
	if !session.matches(source) {
		return AWSSession{}, SessionRecipeChangedError(r.Alias)
	}
	if session.expired() {
		return AWSSession{}, SessionExpiredError(r.Alias)
	}
	return session, nil
}

// awsVaultExport runs aws-vault and returns what it printed. A package variable
// so a test can stand in for the binary.
//
// stdin and stderr stay attached to the terminal so aws-vault can ask for an
// MFA code or a keychain password; stdout is the credentials and goes nowhere
// but the caller.
var awsVaultExport = func(ctx context.Context, source config.AWSSource) ([]byte, error) {
	binary, err := exec.LookPath("aws-vault")
	if err != nil {
		return nil, AWSVaultMissingError()
	}
	cmd := exec.CommandContext(ctx, binary, awsVaultArgs(source)...)
	cmd.Stdin = os.Stdin
	cmd.Stderr = os.Stderr
	output, err := cmd.Output()
	if err != nil {
		return nil, AWSVaultFailedError(source.Profile, exitCode(err))
	}
	return output, nil
}

// awsVaultArgs is the whole command line. It is fixed: the config supplies a
// profile name and a duration, both validated, and never a command, and the
// profile sits after "--" so nothing in it can be taken for a flag.
func awsVaultArgs(source config.AWSSource) []string {
	args := []string{"export", "--format=json"}
	if source.Duration != "" {
		args = append(args, "--duration="+source.Duration)
	}
	return append(args, "--", source.Profile)
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

// processCredentials is the credential_process document aws-vault prints.
type processCredentials struct {
	Version         int    `json:"Version"`
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string `json:"SecretAccessKey"`
	SessionToken    string `json:"SessionToken"`
	Expiration      string `json:"Expiration"`
}

// parseAWSVaultExport turns aws-vault's output into a session, or refuses it.
//
// Only temporary credentials are accepted. A document with no session token or
// no expiry is a long-lived access key, which is not something to copy out of
// aws-vault's keychain into this one. Nothing from the document reaches an
// error message.
func parseAWSVaultExport(source config.AWSSource, raw []byte) (AWSSession, error) {
	var doc processCredentials
	if err := json.Unmarshal(raw, &doc); err != nil || doc.Version != 1 {
		return AWSSession{}, AWSVaultOutputError(source.Profile, "it was not a version 1 credential document")
	}
	if doc.SessionToken == "" || doc.Expiration == "" {
		return AWSSession{}, AWSVaultOutputError(source.Profile,
			"it held long-lived credentials, and only temporary ones are stored")
	}
	expiresAt, err := time.Parse(time.RFC3339, doc.Expiration)
	if err != nil {
		return AWSSession{}, AWSVaultOutputError(source.Profile, "its expiry could not be read")
	}
	session := AWSSession{
		AWSKeys: AWSKeys{
			AccessKeyID:     doc.AccessKeyID,
			SecretAccessKey: doc.SecretAccessKey,
			SessionToken:    doc.SessionToken,
		},
		ExpiresAt:    expiresAt,
		Profile:      source.Profile,
		AllowedHosts: awsAllowedHosts(&source),
	}
	if !session.complete() {
		return AWSSession{}, AWSVaultOutputError(source.Profile, "it was missing an access key")
	}
	if session.expired() {
		return AWSSession{}, AWSVaultOutputError(source.Profile, "the credentials had already expired")
	}
	return session, nil
}

// LoginAWS logs a person in through the credential's source and stores the
// session, replacing whatever it had.
func LoginAWS(ctx context.Context, alias string) (SessionInfo, error) {
	entry, err := lookup(alias)
	if err != nil {
		return SessionInfo{}, err
	}
	if err := validateAWS(alias, entry); err != nil {
		return SessionInfo{}, err
	}
	if !awsKeepsSession(entry) {
		return SessionInfo{}, NoSessionToLogInError(alias)
	}
	// Checked before aws-vault runs, so a person is not walked through an MFA
	// prompt for a session that then has nowhere to go.
	if err := requireKeychain(alias); err != nil {
		return SessionInfo{}, err
	}
	// aws-vault refuses to run inside one of its own subshells, and says so in
	// terms of itself rather than of the command a person actually typed.
	if os.Getenv("AWS_VAULT") != "" {
		return SessionInfo{}, NestedAWSVaultError(alias)
	}

	source := *entry.AWS
	raw, err := awsVaultExport(ctx, source)
	if err != nil {
		return SessionInfo{}, err
	}
	session, err := parseAWSVaultExport(source, raw)
	if err != nil {
		return SessionInfo{}, err
	}
	if err := saveAWSSession(alias, session); err != nil {
		return SessionInfo{}, err
	}
	return SessionInfo{LoggedIn: true, ExpiresAt: session.ExpiresAt}, nil
}

// requireKeychain refuses to go on without somewhere safe to put a session.
func requireKeychain(alias string) error {
	if !keychain.Available() {
		return KeychainRequiredError(alias)
	}
	if keychainLocked() {
		return KeychainLockedError(alias)
	}
	return nil
}

// saveAWSSession writes a session to the keychain and marks the entry as
// holding one.
//
// It does not go through storeCredential, whose answer to a keychain it cannot
// write to is plaintext in config.json. It also works on the entry as it stands
// inside the lock: a credential edited while aws-vault was waiting on a person
// is not the one these keys were obtained for.
func saveAWSSession(alias string, session AWSSession) error {
	encoded, err := json.Marshal(session)
	if err != nil {
		return err
	}
	return config.Update(func(cfg *config.Config) error {
		entry, ok := cfg.Credentials[alias]
		if !ok || !session.obtainedFor(entry) {
			return SessionChangedError(alias)
		}
		if err := requireKeychain(alias); err != nil {
			return err
		}
		if err := keychain.Set(sessionAccount(alias), string(encoded)); err != nil {
			return KeychainRequiredError(alias)
		}
		entry.Session = Sentinel
		cfg.SetCredential(alias, entry)
		return nil
	})
}

// describeAWSSession is the safe-to-display view of a stored AWS session. A
// session obtained under a different recipe reads as not logged in, because
// that is what a query would find.
func describeAWSSession(alias string, entry config.Credential) SessionInfo {
	raw, found := lookupField(sessionField, alias, entry)
	if !found || entry.Session != Sentinel {
		return SessionInfo{}
	}
	session, err := decodeAWSSession(alias, raw)
	if err != nil || !session.obtainedFor(entry) {
		return SessionInfo{}
	}
	return SessionInfo{LoggedIn: true, ExpiresAt: session.ExpiresAt}
}
