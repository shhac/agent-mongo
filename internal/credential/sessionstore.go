package credential

// How a stored session is renewed without two processes racing each other:
// lib-agent-oauth-client's TokenSource does the locking and the refresh, and
// sessionStore is where it reads and writes. The session's type and its
// encoding live in session.go.

import (
	"net/url"
	"path/filepath"
	"strings"

	oauthclient "github.com/shhac/lib-agent-oauth-client"

	"github.com/shhac/agent-mongo/internal/config"
)

// sessionLockPath is the file a refresh of alias's session locks. It sits
// beside config.json, which tests already isolate, rather than in a state
// directory nothing points elsewhere.
func sessionLockPath(alias string) string {
	return filepath.Join(config.Dir(), "sessions", url.PathEscape(alias)+".lock")
}

// sessionStore is the oauthclient.Store for one credential's session as seen
// from one deployment.
//
// Every Load reads config and keychain afresh. The copy a Resolution carries
// was taken before the refresh lock was held, so re-reading it would hand the
// loser of a race the refresh token the winner just spent.
//
// Every Load also re-checks the host binding, because the session read under
// the lock may not be the one checked before it: a login against another
// deployment can replace it in between.
type sessionStore struct {
	alias string
	host  string
	// refreshedFrom is the refresh token the last Load returned. Save writes
	// only if the stored session still holds it — otherwise a login or logout
	// landed mid-refresh, and writing would undo it.
	refreshedFrom string
}

func newSessionStore(alias, host string) *sessionStore {
	return &sessionStore{alias: alias, host: host}
}

func (s *sessionStore) Load() (oauthclient.Session, error) {
	entry, err := lookup(s.alias)
	if err != nil {
		return oauthclient.Session{}, err
	}
	session, err := storedSession(s.alias, entry)
	if err != nil {
		return oauthclient.Session{}, err
	}
	if err := checkSessionHost(s.alias, session.Host, s.host); err != nil {
		return oauthclient.Session{}, err
	}
	s.refreshedFrom = session.RefreshToken
	return session.Session, nil
}

// Save writes a renewed session, changing nothing else about the credential.
//
// It works on the entry as it stands inside config.Update, not on an earlier
// copy, so a concurrent edit to the rest of the credential survives. Where
// the session lives does not change: a keychain-backed session is rewritten
// in the keychain — refused, not moved to config.json, when the keychain is
// locked — and a plaintext one stays plaintext.
func (s *sessionStore) Save(renewed oauthclient.Session) error {
	return config.Update(func(cfg *config.Config) error {
		entry, ok := cfg.Credentials[s.alias]
		if !ok || entry.ResolvedKind() != config.KindOIDC || !KeepsSession(entry) {
			return SessionChangedError(s.alias)
		}
		current, err := storedSession(s.alias, entry)
		if err != nil {
			return err
		}
		if current.RefreshToken != s.refreshedFrom || !strings.EqualFold(current.Host, s.host) {
			return SessionChangedError(s.alias)
		}

		encoded, err := encodeSession(Session{Session: renewed, Host: current.Host})
		if err != nil {
			return err
		}
		if entry.Session != Sentinel {
			entry.Session = encoded
			cfg.SetCredential(s.alias, entry)
			return nil
		}
		if keychainLocked() {
			return KeychainLockedError(s.alias)
		}
		return keychain.Set(sessionAccount(s.alias), encoded)
	})
}

func (s *sessionStore) Delete() error { return ClearSession(s.alias) }

// storedSession reads a credential's session from wherever it lives.
func storedSession(alias string, entry config.Credential) (Session, error) {
	raw, found := lookupField(sessionField, alias, entry)
	if !found && entry.Session == Sentinel && keychainLocked() {
		return Session{}, KeychainLockedError(alias)
	}
	if !found {
		return Session{}, NotLoggedInError(alias)
	}
	return decodeSession(alias, raw)
}

// checkSessionHost refuses to present a session to a deployment other than the
// one it was obtained for. The driver binds nothing, and an agent can point a
// connection wherever it likes, so this is the check that makes a stored
// session safe to keep.
//
// It fails closed. An empty target is a URI whose host could not be read, and
// an empty binding is a session that was never tied to a deployment; neither
// is a reason to hand over a token, and skipping the check for either would
// make an unreadable connection string the way around it.
func checkSessionHost(alias, boundTo, target string) error {
	if target == "" || boundTo == "" || !strings.EqualFold(boundTo, target) {
		return SessionHostMismatchError(alias, boundTo, target)
	}
	return nil
}
