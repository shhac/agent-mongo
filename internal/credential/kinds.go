package credential

import (
	"slices"

	"github.com/shhac/agent-mongo/internal/config"
)

// kindHandler is what a credential kind supplies. One entry in the kinds table
// is the single place a kind is registered.
type kindHandler struct {
	// fields are the kind's keychain-backed fields, in resolution order.
	fields []secretField
	// validate rejects a stored entry this kind cannot drive. Nil when any
	// entry of this kind is usable.
	validate func(alias string, entry config.Credential) error
	// allowedHosts is where an entry of this kind may authenticate. A kind
	// that declares it is held to the whole endpoint policy (requireTrustedEndpoint);
	// nil means the kind places no constraints on where it authenticates.
	allowedHosts func(entry config.Credential) []string
	// mechanism is the driver mechanism only this kind may drive. A connection
	// string naming it is refused for every other kind, and for none. Empty
	// when the kind claims no mechanism of its own.
	mechanism string
	// session is how the kind keeps a session a person logs in to. Nil when
	// the kind never does.
	session *sessionHooks
}

// sessionHooks is a kind's answer to the three questions asked of a session
// without knowing whose it is.
type sessionHooks struct {
	// keeps reports whether this entry is one a person logs in to.
	keeps func(entry config.Credential) bool
	// require fails unless the resolved credential can authenticate right now.
	require func(r Resolution) error
	// describe is the safe-to-display view of the stored session.
	describe func(alias string, entry config.Credential) SessionInfo
}

var kinds = map[config.Kind]kindHandler{
	config.KindSCRAM: {fields: scramFields},
	config.KindOIDC: {
		fields:       oidcFields,
		validate:     validateOIDC,
		allowedHosts: func(entry config.Credential) []string { return allowedHostsFor(entry.Flow) },
		mechanism:    "MONGODB-OIDC",
		session: &sessionHooks{
			keeps:    oidcKeepsSession,
			require:  requireOIDCSession,
			describe: describeOIDCSession,
		},
	},
	config.KindAWS: {
		fields:       awsFields,
		validate:     validateAWS,
		allowedHosts: func(entry config.Credential) []string { return awsAllowedHosts(entry.AWS) },
		mechanism:    "MONGODB-AWS",
		session: &sessionHooks{
			keeps:    awsKeepsSession,
			require:  requireAWSSession,
			describe: describeAWSSession,
		},
	},
}

func handlerFor(kind config.Kind) (kindHandler, bool) {
	h, ok := kinds[kind]
	return h, ok
}

// SupportedKinds lists the kinds this build implements, derived from the
// dispatch table so it cannot advertise a kind nothing drives. A hand-written
// list fails by telling the reader to choose from a set that is not real.
func SupportedKinds() []string { return sortedNames(kinds) }

// requireHandler dispatches to a kind, or names the kinds this build has.
func requireHandler(alias string, kind config.Kind) (kindHandler, error) {
	h, ok := handlerFor(kind)
	if !ok {
		return kindHandler{}, UnsupportedKindError(alias, kind)
	}
	return h, nil
}

func (h kindHandler) validateEntry(alias string, entry config.Credential) error {
	if h.validate == nil {
		return nil
	}
	return h.validate(alias, entry)
}

func (h kindHandler) checkEndpoint(entry config.Credential, uri string) error {
	if h.allowedHosts == nil {
		return nil
	}
	return requireTrustedEndpoint(h.allowedHosts(entry), uri)
}

// sessionHooksFor is the session behaviour of an entry's kind, when it has any.
func sessionHooksFor(kind config.Kind) (*sessionHooks, bool) {
	h, ok := handlerFor(kind)
	return h.session, ok && h.session != nil
}

// sortedNames lists a string-keyed table's keys in order, for the
// self-correcting "valid values" part of an error.
func sortedNames[K ~string, V any](table map[K]V) []string {
	names := make([]string, 0, len(table))
	for key := range table {
		names = append(names, string(key))
	}
	slices.Sort(names)
	return names
}
