// Package credential resolves credential aliases to the auth material the
// MongoDB driver needs, and persists it.
//
// SCRAM credentials keep their username and password in the OS keychain when
// one is available, falling back to plaintext in config.json. A keychain-backed
// field holds the Sentinel in config.json; the real value lives in the keychain
// service "app.paulie.agent-mongo" under the accounts "username:<alias>" and
// "password:<alias>".
//
// Every kind-sensitive operation dispatches through the kinds table rather than
// testing for a kind inline, so registering a kind is one table entry instead of
// a hunt for the places that branch. A kind this build does not implement is a
// named error rather than a guess at SCRAM: guessing would run the
// plaintext-upgrade path over a credential whose empty username and password
// are correct rather than missing.
package credential

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	out "github.com/shhac/lib-agent-output"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/mongouri"
)

const (
	// Sentinel marks a config.json field whose real value is in the keychain.
	Sentinel = "__KEYCHAIN__"
	// Service is the reverse-DNS keychain service id.
	Service = "app.paulie.agent-mongo"

	StorageKeychain = "keychain"
	StorageConfig   = "config"
)

// Resolution is a credential resolved to usable auth material. It is only
// meaningful alongside a nil error; Resolve returns the zero value on failure
// so a caller cannot mistake an unresolved sentinel for a password.
type Resolution struct {
	Alias      string
	Kind       config.Kind
	Credential config.Credential
}

// OIDCFlow returns the flow of an OIDC credential.
//
// oidcCredential in internal/mongo needs the flow and would otherwise
// dereference it on an invariant held only by the resolution path. Resolution
// is a plain struct any caller can build, so the guarantee is stated here
// rather than assumed there.
func (r Resolution) OIDCFlow() (config.Flow, error) {
	if r.Kind != config.KindOIDC {
		return config.Flow{}, UnsupportedKindError(r.Alias, r.Kind)
	}
	if r.Credential.Flow == nil {
		return config.Flow{}, MissingFlowError(r.Alias)
	}
	return *r.Credential.Flow, nil
}

// AccessToken returns the token agent-mongo holds for this credential.
//
// It exists so flow execution stays in this package: internal/mongo wraps it in
// a driver callback and knows nothing about files, keychains or refreshes. The
// clock and HTTP seams the flows need are here too.
//
// Not every flow has one. The platform-identity flows leave the driver to fetch
// the token itself, and asking those for one is a programming error rather than
// a runtime condition.
//
// host is the deployment the token is about to be sent to, so a flow holding a
// stored session can refuse to present it anywhere else.
func (r Resolution) AccessToken(ctx context.Context, host string) (string, error) {
	flow, err := r.OIDCFlow()
	if err != nil {
		return "", err
	}
	h, ok := flowHandlerFor(flow.Type)
	if !ok {
		return "", UnsupportedFlowError(r.Alias, flow.Type)
	}
	if h.token == nil {
		return "", FlowSuppliesNoTokenError(r.Alias, flow.Type)
	}
	return h.token(ctx, r.Alias, r.Credential, host)
}

// CheckConnection asks this credential's kind whether it may authenticate
// against the given endpoint, using the entry already resolved rather than
// re-reading it. The alias-taking CheckConnection is for callers that have no
// resolution yet, which is the case when a connection is being wired up.
func (r Resolution) CheckConnection(uri string) error {
	h, err := requireHandler(r.Alias, r.Kind)
	if err != nil {
		return err
	}
	if err := checkMechanism(uri, r.Kind); err != nil {
		return err
	}
	return h.checkEndpoint(r.Credential, uri)
}

// mechanismKinds are the mechanisms a connection string may only ask for
// through a credential of the matching kind.
//
// Both send the server something another server could use, and the rules about
// where that may go live on the credential. The driver will happily run either
// from the URI alone, on the identity the environment holds, so a connection
// string naming one with no credential — or with a SCRAM one — would otherwise
// walk straight past the allowlist.
var mechanismKinds = map[string]config.Kind{
	"MONGODB-AWS":  config.KindAWS,
	"MONGODB-OIDC": config.KindOIDC,
}

func checkMechanism(uri string, kind config.Kind) error {
	requested := mongouri.ParseAuthMechanismFromURI(uri)
	for mechanism, required := range mechanismKinds {
		if strings.EqualFold(requested, mechanism) && kind != required {
			return MechanismNeedsCredentialError(mechanism, required)
		}
	}
	return nil
}

// CheckUncredentialedConnection is CheckConnection for a connection with no
// credential attached: it has no kind, so it may not name a mechanism that
// needs one.
func CheckUncredentialedConnection(uri string) error { return checkMechanism(uri, "") }

// Resolve turns an alias into usable auth material, or returns a
// self-correcting error naming the fix. This is the authenticate path, and the
// only one that may migrate an entry to better storage as a side effect.
func Resolve(alias string) (Resolution, error) {
	r, err := read(alias)
	if err != nil {
		return Resolution{}, err
	}
	migrateToKeychain(r.handler, alias, r.entry)
	return r.Resolution, nil
}

// Inspect resolves an alias exactly as Resolve does but writes nothing.
//
// Callers that want to know what is stored rather than to authenticate with it
// use this. Going through Resolve would migrate a plaintext credential into the
// keychain as a side effect of reading it, which is wrong on a path that may be
// about to refuse the operation it was checking for.
func Inspect(alias string) (Resolution, error) {
	r, err := read(alias)
	return r.Resolution, err
}

// reading is what the shared read produces: the resolution a caller wants, plus
// the two things only the migration step needs — the entry as it is stored
// (migration decides from that, not from what was resolved) and the handler
// already looked up, so Resolve does not repeat the lookup.
type reading struct {
	Resolution
	entry   config.Credential
	handler kindHandler
}

// read is the pure half both entry points share: look the entry up, dispatch to
// its kind, resolve its secrets. It writes nothing.
func read(alias string) (reading, error) {
	entry, err := lookup(alias)
	if err != nil {
		return reading{}, err
	}
	kind := entry.ResolvedKind()
	h, err := requireHandler(alias, kind)
	if err != nil {
		return reading{}, err
	}
	if err := h.validateEntry(alias, entry); err != nil {
		return reading{}, err
	}
	cred, err := resolveFields(h.fields, alias, entry)
	if err != nil {
		return reading{}, err
	}
	return reading{
		Resolution: Resolution{Alias: alias, Kind: kind, Credential: cred},
		entry:      entry,
		handler:    h,
	}, nil
}

// All returns the raw stored entries (sentinels intact, secrets unresolved).
func All() map[string]config.Credential {
	entries := config.Read().Credentials
	if entries == nil {
		return map[string]config.Credential{}
	}
	return entries
}

func Aliases() []string { return aliasesOf(All()) }

// aliasesOf is the sorted-alias logic split out from Aliases so a caller
// already holding the config lock can answer from its own snapshot instead of
// re-reading the file.
func aliasesOf(entries map[string]config.Credential) []string { return sortedNames(entries) }

// lookup is the stored entry for an alias, secrets unresolved.
func lookup(alias string) (config.Credential, error) {
	entry, ok := config.Read().Credentials[alias]
	if !ok {
		return config.Credential{}, NotFoundError(alias)
	}
	return entry, nil
}

// Store persists a credential, dispatching on its kind. Returns which storage
// held the secret ("keychain" or "config").
func Store(alias string, cred config.Credential) (string, error) {
	h, err := requireHandler(alias, cred.ResolvedKind())
	if err != nil {
		return "", err
	}
	return storeCredential(h, alias, cred)
}

// ConnectionsUsing lists connection aliases that reference this credential.
func ConnectionsUsing(credentialAlias string) []string {
	return connectionsUsing(config.Connections(), credentialAlias)
}

// connectionsUsing is ConnectionsUsing over a caller-supplied snapshot, so the
// check can run against the config the lock just loaded.
func connectionsUsing(conns map[string]config.Connection, credentialAlias string) []string {
	// Stays nil when nothing matches: `credential list` marshals this straight
	// to JSON, where nil is null and an empty slice would be [].
	var used []string
	for alias, conn := range conns {
		if conn.Credential == credentialAlias {
			used = append(used, alias)
		}
	}
	slices.Sort(used)
	return used
}

// Remove deletes the kind's keychain secrets inside the same critical section
// that drops the config entry, so the two cannot be separated by a concurrent
// writer re-adding the alias between them. A credential a connection still
// references is refused.
func Remove(alias string) error {
	_, err := remove(alias, false)
	return err
}

// RemoveAndDetach is Remove for a credential still in use: it clears the
// reference from every connection naming it, in the same critical section, and
// reports which ones. Either all of that happens or none of it does.
func RemoveAndDetach(alias string) (detachedFrom []string, err error) {
	return remove(alias, true)
}

func remove(alias string, detach bool) (detachedFrom []string, err error) {
	err = config.Update(func(cfg *config.Config) error {
		entry, ok := cfg.Credentials[alias]
		if !ok {
			return notFoundError(alias, aliasesOf(cfg.Credentials))
		}
		used := connectionsUsing(cfg.Connections, alias)
		if len(used) > 0 && !detach {
			return fmt.Errorf(
				"Credential %q is used by connections: %s. Remove or update those connections first.",
				alias, strings.Join(used, ", "))
		}
		for _, connAlias := range used {
			conn := cfg.Connections[connAlias]
			conn.Credential = ""
			cfg.Connections[connAlias] = conn
		}
		detachedFrom = used

		// Ask the kind which accounts it owns rather than naming SCRAM's pair:
		// a kind whose secret is not a username and password would otherwise
		// keep live material in the keychain with nothing left to reference it.
		if h, ok := handlerFor(entry.ResolvedKind()); ok {
			for _, account := range keychainAccountsFor(h.fields, alias) {
				_ = keychain.Delete(account)
			}
		} else {
			// An entry written by a newer build. Removing it is still the
			// user's call — refusing would make the entry unremovable — but say
			// plainly that its secret may outlive it.
			out.WriteNotice(os.Stderr, fmt.Sprintf(
				"credential %q has unsupported kind %q; any keychain secret it owns was left in place",
				alias, entry.ResolvedKind()), "")
		}

		delete(cfg.Credentials, alias)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return detachedFrom, nil
}

// CheckConnection asks the credential's kind whether it may be used with this
// connection string.
//
// It runs both when a connection is wired up and again at connect: the first so
// a mistake is caught while the user is still looking at it, the second because
// the connection string can change afterwards and the check is a safety
// boundary, not a convenience. A credential that does not resolve is not this
// function's problem, so an unreadable secret passes here and fails later with
// its own error.
func CheckConnection(alias, uri string) error {
	entry, err := lookup(alias)
	if err != nil {
		return err
	}
	// The endpoint hooks read only the entry's recipe, never its secrets, so
	// the unresolved entry stands in for a resolution.
	return Resolution{Alias: alias, Kind: entry.ResolvedKind(), Credential: entry}.CheckConnection(uri)
}

// StorageType reports where an entry's secret lives. It takes the entry rather
// than an alias so a caller rendering a list computes every column from one
// read of config.json instead of one read per row.
func StorageType(entry config.Credential) string {
	h, ok := handlerFor(entry.ResolvedKind())
	if !ok {
		return StorageConfig
	}
	return storageTypeFor(h.fields, entry)
}
