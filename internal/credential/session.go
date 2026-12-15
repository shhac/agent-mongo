package credential

// What a session is, and how it is kept: the type, its storage in the OS
// keychain, and the safe-to-display view of it. What the device flow *does*
// with one — logging in, presenting a token, renewing it — lives in
// devicelogin.go; the field declaration that says where a session is stored is
// the OIDC kind's, in oidc.go.

import (
	"encoding/json"
	"time"

	oauthclient "github.com/shhac/lib-agent-oauth-client"

	"github.com/shhac/agent-mongo/internal/config"
)

// sessionAccount is the keychain account holding a credential's session.
func sessionAccount(alias string) string { return "session:" + alias }

// Session is what a completed device login leaves behind.
//
// Issuer and ClientID are recorded because a refresh needs them and the flow
// stores neither: they come from the server at login time, which is what keeps
// a hand-edited config from pointing the login at a different provider. Host is
// the deployment the session was obtained for — its whole seed list, as
// mongouri.HostKey renders it — and the token is not presented anywhere else.
//
// The embedded session's fields serialize alongside host, flat, so a session
// stored before the protocol client moved into lib-agent-oauth-client reads
// back unchanged.
type Session struct {
	oauthclient.Session
	Host string `json:"host"`
}

// usable reports whether the access token can still be presented, leaving room
// for the request it is about to be used on.
func (s Session) usable() bool { return s.Usable(now(), refreshLeeway) }

func encodeSession(session Session) (string, error) {
	encoded, err := json.Marshal(session)
	return string(encoded), err
}

func decodeSession(alias, raw string) (Session, error) {
	if raw == "" {
		return Session{}, NotLoggedInError(alias)
	}
	var session Session
	if err := json.Unmarshal([]byte(raw), &session); err != nil {
		return Session{}, CorruptSessionError(alias)
	}
	return session, nil
}

// storeSession writes a session back, preserving the rest of the credential.
//
// It goes straight to storeCredential with the OIDC kind's own fields rather
// than through Store. Store re-dispatches on kind, so a refresh — reached from
// inside the OIDC kind's own flow — would re-enter the kinds table, and that
// loop is what made the two tables an initialization cycle. It also re-ran the
// flow validation, on a recipe that had just been driven successfully.
func storeSession(alias string, cred config.Credential, session Session) error {
	encoded, err := encodeSession(session)
	if err != nil {
		return err
	}
	cred.Session = encoded
	_, err = storeCredential(kindHandler{fields: oidcFields}, alias, cred)
	return err
}

// RequireSession reports whether a credential is in a state to authenticate at
// all, without touching the network.
//
// The token itself is fetched inside the driver's callback, which only runs
// once a connection has been established — so a credential nobody has logged in
// with would otherwise surface as a connection or DNS failure, hiding the one
// error that says what to do. This is checked before connecting so "run
// credential login" arrives first.
//
// It deliberately does not refresh: an expired session may still be renewable,
// and finding out is the callback's job.
func (r Resolution) RequireSession() error {
	if !KeepsSession(r.Credential) {
		return nil
	}
	if r.Kind == config.KindAWS {
		_, _, err := r.AWSKeys()
		return err
	}
	session, err := decodeSession(r.Alias, r.Credential.Session)
	if err != nil {
		return err
	}
	if session.AccessToken == "" {
		return NotLoggedInError(r.Alias)
	}
	return nil
}

// SaveSession stores a completed login against a credential, replacing whatever
// session it had.
func SaveSession(alias string, session Session) error {
	entry, err := lookup(alias)
	if err != nil {
		return err
	}
	return storeSession(alias, entry, session)
}

// ClearSession ends a session without removing the credential, which is the
// operation an administrator asks for: stop the access, keep the configuration.
//
// Read and written inside one critical section, so a credential re-added or
// edited concurrently is not reverted to the snapshot this started from.
func ClearSession(alias string) error {
	return config.Update(func(cfg *config.Config) error {
		entry, ok := cfg.Credentials[alias]
		if !ok {
			return notFoundError(alias, aliasesOf(cfg.Credentials))
		}
		if !KeepsSession(entry) {
			return NoSessionToClearError(alias)
		}
		account := sessionField.account(alias)
		_ = keychain.Delete(account)
		// Asked rather than trusted from Delete's result, which also fails for
		// an entry that was never there. A logout that reports success while
		// the session is still in the keychain is the one outcome to rule out.
		if _, remains := keychain.Get(account); remains {
			return SessionNotClearedError(alias)
		}
		*sessionField.value(&entry) = ""
		cfg.SetCredential(alias, entry)
		return nil
	})
}

// KeepsSession reports whether a credential keeps a session: an OIDC
// credential on a flow a person logs in to, or an AWS one on a source a person
// logs in to.
//
// Asked wherever a session matters — logging in and out, describing a
// session, rendering a row, renewing one — and previously written at several
// strengths, so logging out an OIDC credential on a platform-identity flow
// reported success and told the person to log in again, for a credential that
// can never be logged in. The flows table is the one place that says which
// flows qualify.
func KeepsSession(entry config.Credential) bool {
	if entry.ResolvedKind() == config.KindAWS {
		return awsKeepsSession(entry)
	}
	if entry.ResolvedKind() != config.KindOIDC || entry.Flow == nil {
		return false
	}
	h, ok := flowHandlerFor(entry.Flow.Type)
	return ok && h.keepsSession
}

// SessionInfo is what may safely be shown about a stored session: whether there
// is one and when it runs out. Never the tokens.
type SessionInfo struct {
	LoggedIn  bool
	ExpiresAt time.Time
	Host      string
}

// DescribeSession reports a credential's session state for display.
//
// It resolves through the keychain but never fails: a credential with no
// session, an unreadable one, or a kind that keeps none all read as "not logged
// in", because this answers a listing rather than an authentication.
func DescribeSession(alias string, entry config.Credential) SessionInfo {
	if !KeepsSession(entry) {
		return SessionInfo{}
	}
	if entry.ResolvedKind() == config.KindAWS {
		return describeAWSSession(alias, entry)
	}

	raw, found := lookupField(sessionField, alias, entry)
	if !found {
		return SessionInfo{}
	}
	session, err := decodeSession(alias, raw)
	if err != nil {
		return SessionInfo{}
	}
	return SessionInfo{
		LoggedIn:  session.AccessToken != "",
		ExpiresAt: session.ExpiresAt,
		Host:      session.Host,
	}
}

// SessionExpired reports whether a session has run out, for a caller deciding
// what to tell a person rather than whether to refresh.
func (s SessionInfo) SessionExpired() bool {
	return s.LoggedIn && !s.ExpiresAt.IsZero() && !now().Before(s.ExpiresAt)
}
