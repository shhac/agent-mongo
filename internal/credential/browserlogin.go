package credential

// What the browser flow does at login: the authorization code grant with PKCE,
// redirected back to a loopback listener. Once it has a session, everything
// else — storing, renewing, presenting, the host binding — is shared with the
// device flow.

import (
	"context"
	"slices"
	"time"

	oauthclient "github.com/shhac/lib-agent-oauth-client"

	"github.com/shhac/agent-mongo/internal/config"
)

// browserLoginTimeout bounds the wait for the redirect. The driver gives its
// human callback five minutes, and its context ends the wait first if that is
// sooner.
const browserLoginTimeout = 5 * time.Minute

// BrowserPrompt is what a person needs to finish a browser login.
type BrowserPrompt struct {
	// URL is where to log in. Always shown, because opening a browser is
	// best-effort.
	URL string
	// Opened reports whether a browser was launched at URL.
	Opened bool
}

// BrowserLoginOptions are a browser login's interactive parts.
type BrowserLoginOptions struct {
	// Open launches a browser; nil leaves it to the person.
	Open   func(url string) error
	Prompt func(BrowserPrompt)
}

// BrowserLogin is the browser flow's LoginFunc for a credential.
func BrowserLogin(flow *config.Flow, opts BrowserLoginOptions) LoginFunc {
	return func(ctx context.Context, idp IDPInfo, host string) (Session, error) {
		return RunBrowserLogin(ctx, idp, host, browserRedirect(flow), opts)
	}
}

// RunBrowserLogin performs the interactive half of the browser flow: listen on
// the registered loopback redirect, send the person to the provider, and
// redeem the code that comes back.
func RunBrowserLogin(
	ctx context.Context, idp IDPInfo, host, redirectURI string, opts BrowserLoginOptions,
) (Session, error) {
	provider, err := identityProvider.Discover(ctx, idp.Issuer)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	loopback, err := oauthclient.ParseLoopbackRedirect(redirectURI)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	loopback.AppName = "agent-mongo"
	callback, err := oauthclient.Listen(loopback)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	defer callback.Close()

	req, err := provider.NewAuthCodeRequest(idp.ClientID, callback.RedirectURI(), browserScopes(idp.Scopes))
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	authorizeURL, err := provider.AuthorizeURL(req)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	opened := opts.Open != nil && opts.Open(authorizeURL) == nil
	if opts.Prompt != nil {
		opts.Prompt(BrowserPrompt{URL: authorizeURL, Opened: opened})
	}

	code, err := callback.Wait(ctx, req, browserLoginTimeout)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	token, err := identityProvider.ExchangeCode(ctx, provider, req, code)
	if err != nil {
		return Session{}, LoginFailedError(err)
	}
	return Session{Session: oauthclient.NewSession(idp.Issuer, idp.ClientID, token), Host: host}, nil
}

// browserScopes is what the server asks for, plus openid, which makes the
// request an OpenID Connect one, and offline_access, without which providers
// such as JumpCloud issue no refresh token — and the session would end with
// its first access token, an hour later.
func browserScopes(requested []string) []string {
	scopes := slices.Clone(requested)
	for _, required := range []string{"openid", "offline_access"} {
		if !slices.Contains(scopes, required) {
			scopes = append(scopes, required)
		}
	}
	return scopes
}
