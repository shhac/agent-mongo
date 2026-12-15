package credential

import (
	"fmt"

	"github.com/spf13/cobra"

	oauthclient "github.com/shhac/lib-agent-oauth-client"
	out "github.com/shhac/lib-agent-output"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/mongo"
	"github.com/shhac/agent-mongo/internal/output"
)

func registerLogin(parent *cobra.Command, globals func() *shared.GlobalFlags) {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login <credential>",
		Short: "Log in a credential that keeps a session (OIDC device/browser, AWS aws-vault)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			alias := args[0]
			if credstore.All()[alias].ResolvedKind() == config.KindAWS {
				return loginAWS(cmd, alias)
			}

			// The root's -c/--connection, not a flag of our own: declaring
			// one here shadowed the persistent flag, and cobra drops a
			// persistent flag whose name is already taken, so "credential
			// login corp -c prod" failed with "unknown shorthand flag".
			conn, connAlias, err := connectionForLogin(alias, globals().Connection)
			if err != nil {
				return err
			}
			// The same endpoint rules a query is held to: a login carries a
			// token back, so it must not happen over plaintext or against a
			// host this credential is not allowed to talk to.
			if err := credstore.CheckConnection(alias, conn.ConnectionString); err != nil {
				return err
			}
			entry := credstore.All()[alias]
			if !credstore.KeepsSession(entry) {
				return credstore.NoSessionToLogInError(alias)
			}

			appName := mongo.AppName(globals().Version)
			session, err := mongo.Login(cmd.Context(), conn, appName, loginFlow(cmd, entry.Flow, noBrowser))
			if err != nil {
				return err
			}
			if err := credstore.SaveSession(alias, session); err != nil {
				return err
			}

			return output.PrintRaw(loginReceipt(alias, connAlias, session))
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false,
		"Browser flow: print the login URL without opening a browser")
	parent.AddCommand(cmd)
}

// loginFlow picks the person-facing half of the login for a credential's flow.
//
// Either way the prompt is a notice on stderr rather than a record on stdout:
// it is not the command's result, and an agent relaying it to a person needs
// it before the command finishes.
func loginFlow(cmd *cobra.Command, flow *config.Flow, noBrowser bool) credstore.LoginFunc {
	notify := func(text string) { out.WriteNotice(cmd.ErrOrStderr(), text, "") }
	if flow.Type != config.FlowBrowser {
		return credstore.DeviceLogin(func(p credstore.DevicePrompt) { notify(promptText(p)) })
	}
	opts := credstore.BrowserLoginOptions{
		Open:   oauthclient.OpenBrowser,
		Prompt: func(p credstore.BrowserPrompt) { notify(browserPromptText(p)) },
	}
	if noBrowser {
		opts.Open = nil
	}
	return credstore.BrowserLogin(flow, opts)
}

func browserPromptText(p credstore.BrowserPrompt) string {
	if p.Opened {
		return "A browser was opened to sign in. If it did not appear, open " + p.URL
	}
	return "To finish signing in, open " + p.URL + " in a browser on this machine"
}

// loginReceipt is what a completed login reports. Pure, so the shape can be
// asserted without a deployment to log in to.
func loginReceipt(alias, connAlias string, session credstore.Session) map[string]any {
	receipt := map[string]any{
		"ok":         true,
		"credential": alias,
		"connection": connAlias,
		"host":       session.Host,
		"issuer":     session.Issuer,
		"storage":    credstore.StorageType(credstore.All()[alias]),
	}
	if !session.ExpiresAt.IsZero() {
		receipt["expiresAt"] = shared.FormatExpiry(session.ExpiresAt)
	}
	return receipt
}

func promptText(p credstore.DevicePrompt) string {
	if p.VerificationURIComplete != "" {
		return fmt.Sprintf("To finish signing in, open %s and confirm the code %s",
			p.VerificationURIComplete, p.UserCode)
	}
	return fmt.Sprintf("To finish signing in, open %s and enter the code %s",
		p.VerificationURI, p.UserCode)
}

// connectionForLogin decides which deployment to log in against.
//
// A login needs a connection because the server is what names the identity
// provider. When exactly one connection uses the credential the answer is
// obvious and asking would be noise; when several do, guessing would bind the
// session to the wrong host, so the choice is handed back with the list.
func connectionForLogin(credAlias, requested string) (config.Connection, string, error) {
	if requested != "" {
		conn, ok := config.GetConnection(requested)
		if !ok {
			return config.Connection{}, "", config.UnknownConnectionError(requested)
		}
		return conn, requested, nil
	}

	using := credstore.ConnectionsUsing(credAlias)
	switch len(using) {
	case 1:
		conn, _ := config.GetConnection(using[0])
		return conn, using[0], nil
	case 0:
		return config.Connection{}, "", noConnectionForCredentialError(credAlias)
	default:
		return config.Connection{}, "", ambiguousConnectionError(credAlias, using)
	}
}

func noConnectionForCredentialError(credAlias string) error {
	return out.New(
		fmt.Sprintf("No connection uses credential %q, so there is no deployment to log in against", credAlias),
		out.FixableByAgent,
	).WithHint(fmt.Sprintf(
		"Attach it to a connection, or name one: agent-mongo credential login %s --connection <alias>. Available: %s",
		credAlias, config.JoinOrNone(config.ConnectionAliases())))
}

func ambiguousConnectionError(credAlias string, using []string) error {
	return out.New(
		fmt.Sprintf("Credential %q is used by several connections, which may authenticate against different deployments", credAlias),
		out.FixableByAgent,
	).WithHint(fmt.Sprintf(
		"Name the one to log in against: agent-mongo credential login %s --connection <alias>. Using it: %s",
		credAlias, config.JoinOrNone(using)))
}
