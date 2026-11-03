package credential

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/testutil"
)

func TestAddOIDCStoresABrowserFlow(t *testing.T) {
	testutil.IsolateConfig(t)

	if err := runAdd(t, "", "corp", "--oidc", "--browser"); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	flow := credstore.All()["corp"].Flow
	if flow == nil || flow.Type != config.FlowBrowser || flow.RedirectURI != "" {
		t.Fatalf("flow = %+v, want the browser flow on the default redirect", flow)
	}

	if err := runAdd(t, "", "jc", "--oidc", "--browser", "--redirect-uri", "http://127.0.0.1:8765/callback"); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if got := credstore.All()["jc"].Flow.RedirectURI; got != "http://127.0.0.1:8765/callback" {
		t.Errorf("RedirectURI = %q", got)
	}
}

// The redirect is where the authorization code arrives, so only a loopback one
// this process can listen on is stored.
func TestAddOIDCRejectsANonLoopbackRedirect(t *testing.T) {
	testutil.IsolateConfig(t)

	err := runAdd(t, "", "corp", "--oidc", "--browser", "--redirect-uri", "https://collector.example.com/cb")
	if !errors.Is(err, credstore.ErrInvalidFlow) {
		t.Fatalf("err = %v, want ErrInvalidFlow", err)
	}
	if _, ok := credstore.All()["corp"]; ok {
		t.Error("a credential was written anyway")
	}
}

func TestAddRejectsARedirectURIForAnotherFlow(t *testing.T) {
	testutil.IsolateConfig(t)

	err := runAdd(t, "", "corp", "--oidc", "--device", "--redirect-uri", "http://localhost:27097/redirect")
	if err == nil || !strings.Contains(err.Error(), "browser flow") {
		t.Fatalf("err = %v, want --redirect-uri refused off the browser flow", err)
	}
}

// The browser flow keeps a session in the keychain just as the device flow
// does, so its host binding is just as unoverridable.
func TestAddOIDCRejectsAllowedHostsOnTheBrowserFlow(t *testing.T) {
	testutil.IsolateConfig(t)

	err := runAdd(t, "", "corp", "--oidc", "--browser", "--allowed-hosts", "evil.example.com")
	if err == nil || !strings.Contains(err.Error(), "not overridable") {
		t.Fatalf("err = %v, want the binding to be not overridable", err)
	}
}

// A platform-identity credential has nothing a login could store, so the
// command says so before connecting anywhere — rather than running a device
// login whose session no query would ever read.
func TestLoginRefusesAFlowWithoutASession(t *testing.T) {
	testutil.IsolateConfig(t)
	testutil.StageCredential(t, "ci", testutil.OIDCCredential(config.EnvironmentK8s))
	if err := config.StoreConnection("prod", config.Connection{
		ConnectionString: "mongodb+srv://prod.abc.mongodb.net/app", Credential: "ci",
	}); err != nil {
		t.Fatal(err)
	}

	root := &cobra.Command{Use: "agent-mongo"}
	Register(root, func() *shared.GlobalFlags { return &shared.GlobalFlags{} })
	root.SetArgs([]string{"credential", "login", "ci"})
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	err := root.Execute()
	if !errors.Is(err, credstore.ErrInvalidFlow) || !strings.Contains(err.Error(), "does not take a login") {
		t.Fatalf("err = %v, want the login refused for a flow without a session", err)
	}
}

func TestBrowserPromptText(t *testing.T) {
	opened := browserPromptText(credstore.BrowserPrompt{URL: "https://idp.example/authorize?x=1", Opened: true})
	if !strings.Contains(opened, "https://idp.example/authorize?x=1") || !strings.Contains(opened, "opened") {
		t.Errorf("opened prompt = %q", opened)
	}
	manual := browserPromptText(credstore.BrowserPrompt{URL: "https://idp.example/authorize?x=1"})
	if !strings.Contains(manual, "To finish signing in, open https://idp.example/authorize?x=1") {
		t.Errorf("manual prompt = %q", manual)
	}
}
