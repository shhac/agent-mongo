package credential

import (
	"github.com/spf13/cobra"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/output"
)

func registerList(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List stored credentials (passwords redacted)",
		Args:    cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			entries := credstore.All()
			items := make([]any, 0, len(entries))
			for _, name := range credstore.Aliases() {
				items = append(items, listItem(name, entries[name]))
			}
			return output.PrintList(items, nil)
		},
	})
}

// listItem renders one `credential list` row. Username and password appear
// only for the kind that has them, so a row never implies a credential holds
// material it does not.
func listItem(name string, entry config.Credential) map[string]any {
	kind := entry.ResolvedKind()
	item := map[string]any{
		"name":    name,
		"kind":    string(kind),
		"storage": credstore.StorageType(entry),
		"usedBy":  credstore.ConnectionsUsing(name),
	}
	switch kind {
	case config.KindSCRAM:
		username := entry.Username
		if username == credstore.Sentinel {
			username = "(keychain)"
		}
		item["username"] = username
		item["password"] = "***"
	case config.KindOIDC:
		addFlowFields(item, name, entry)
	case config.KindAWS:
		addAWSFields(item, name, entry)
	}
	return item
}

// addFlowFields describes an OIDC credential's flow recipe; empty fields are
// pruned from the row, so only what the flow uses appears.
func addFlowFields(item map[string]any, name string, entry config.Credential) {
	flow := entry.Flow
	if flow == nil {
		return
	}
	item["flow"] = string(flow.Type)
	item["environment"] = flow.Environment
	item["path"] = flow.Path
	item["allowedHosts"] = flow.AllowedHosts
	item["redirectUri"] = flow.RedirectURI
	if credstore.KeepsSession(entry) {
		addSessionState(item, name, entry)
	}
}

// addSessionState reports whether a credential that keeps a session can be
// used right now.
// Never the tokens themselves: this is the row a person reads to decide whether
// they have to log in again.
func addSessionState(item map[string]any, name string, entry config.Credential) {
	info := credstore.DescribeSession(name, entry)
	item["loggedIn"] = info.LoggedIn
	if !info.LoggedIn {
		return
	}
	if info.Host != "" {
		item["boundTo"] = info.Host
	}
	if !info.ExpiresAt.IsZero() {
		item["expiresAt"] = shared.FormatExpiry(info.ExpiresAt)
		item["expired"] = info.SessionExpired()
	}
}
