package credential

import "github.com/shhac/agent-mongo/internal/config"

// validateOIDC is the kinds-table hook: an OIDC credential is exactly its flow
// recipe, so validating the entry is validating the flow.
//
// It runs on every read as well as every write, so a hand-edited config fails
// at the point of use with a self-correcting error naming the valid values,
// rather than somewhere inside the driver.
func validateOIDC(alias string, entry config.Credential) error {
	return ValidateFlow(alias, entry.Flow)
}

// oidcFields is the one thing an OIDC credential may keep in the keychain: its
// session. Only the flows a person logs in to fill it.
var oidcFields = []secretField{sessionField}

// oidcKeepsSession reports whether an entry is an OIDC credential on a flow a
// person logs in to. The flows table is the one place that says which qualify.
//
// Code reached from a flow asks this rather than KeepsSession: that one reads
// the kinds table, whose OIDC entry is built from the flows table, and the
// loop is an initialization cycle.
func oidcKeepsSession(entry config.Credential) bool {
	if entry.ResolvedKind() != config.KindOIDC || entry.Flow == nil {
		return false
	}
	h, ok := flowHandlerFor(entry.Flow.Type)
	return ok && h.keepsSession
}

// requireOIDCSession deliberately does not refresh: an expired session may
// still be renewable, and finding out is the driver callback's job.
func requireOIDCSession(r Resolution) error {
	session, err := decodeSession(r.Alias, r.Credential.Session)
	if err != nil {
		return err
	}
	if session.AccessToken == "" {
		return NotLoggedInError(r.Alias)
	}
	return nil
}

func describeOIDCSession(alias string, entry config.Credential) SessionInfo {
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
