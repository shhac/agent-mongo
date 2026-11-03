package credential

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/shhac/agent-mongo/internal/config"
)

// freeLoopbackRedirect picks a port nothing is listening on, because a
// registered redirect names an explicit port.
func freeLoopbackRedirect(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return fmt.Sprintf("http://localhost:%d/redirect", port)
}

// The whole browser login against the mock provider: the person is sent to
// the authorize URL, the provider redirects back to the loopback listener,
// and the code is redeemed with the PKCE verifier.
func TestRunBrowserLogin(t *testing.T) {
	idp := useMockIDP(t, frozen)
	redirect := freeLoopbackRedirect(t)

	var prompted BrowserPrompt
	browse := func(url string) error {
		go func() {
			resp, err := idp.Client().Get(url)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	session, err := RunBrowserLogin(context.Background(),
		IDPInfo{Issuer: idp.Issuer(), ClientID: "client-1", Scopes: []string{"api://atlas"}},
		testHost, redirect,
		BrowserLoginOptions{Open: browse, Prompt: func(p BrowserPrompt) { prompted = p }})
	if err != nil {
		t.Fatalf("RunBrowserLogin: %v", err)
	}

	if !prompted.Opened || !strings.HasPrefix(prompted.URL, idp.Issuer()+"/authorize?") {
		t.Errorf("prompt = %+v, want the authorize URL, opened", prompted)
	}
	if session.AccessToken != "access-token" || session.RefreshToken != "refresh-token" {
		t.Errorf("session = %+v", session)
	}
	if session.Issuer != idp.Issuer() || session.ClientID != "client-1" || session.Host != testHost {
		t.Errorf("session binding = %+v", session)
	}
	q := idp.AuthorizeQuery
	if q.Get("redirect_uri") != redirect || q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "client-1" {
		t.Errorf("authorize request = %v", q)
	}
	if got := strings.Fields(q.Get("scope")); !slices.Equal(got, []string{"api://atlas", "openid", "offline_access"}) {
		t.Errorf("scope = %v, want the server's plus openid and offline_access", got)
	}
}

// Opening a browser is best-effort: when it fails the person is still given the
// URL, and the login still completes when they open it themselves.
func TestRunBrowserLoginWithoutABrowser(t *testing.T) {
	idp := useMockIDP(t, frozen)
	var prompted BrowserPrompt
	prompt := func(p BrowserPrompt) {
		prompted = p
		go func() {
			if resp, err := idp.Client().Get(p.URL); err == nil {
				_ = resp.Body.Close()
			}
		}()
	}
	_, err := RunBrowserLogin(context.Background(),
		IDPInfo{Issuer: idp.Issuer(), ClientID: "client-1"}, testHost, freeLoopbackRedirect(t),
		BrowserLoginOptions{Open: func(string) error { return errors.New("no display") }, Prompt: prompt})
	if err != nil {
		t.Fatalf("RunBrowserLogin: %v", err)
	}
	if prompted.Opened {
		t.Error("a failed browser launch was reported as opened")
	}
}

func TestRunBrowserLoginReportsADeclinedLogin(t *testing.T) {
	idp := useMockIDP(t, frozen)
	idp.AuthorizeError = "access_denied"
	open := func(url string) error {
		go func() {
			if resp, err := idp.Client().Get(url); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	_, err := RunBrowserLogin(context.Background(),
		IDPInfo{Issuer: idp.Issuer(), ClientID: "client-1"}, testHost, freeLoopbackRedirect(t),
		BrowserLoginOptions{Open: open})
	if err == nil || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("err = %v, want the login reported as declined", err)
	}
}

// A provider with no authorization endpoint cannot do this flow; the error
// says so before anything is opened.
func TestRunBrowserLoginNeedsTheAuthorizationCodeGrant(t *testing.T) {
	idp := useMockIDP(t, frozen)
	idp.OmitAuthorizeEndpoint = true
	opened := false
	_, err := RunBrowserLogin(context.Background(),
		IDPInfo{Issuer: idp.Issuer(), ClientID: "client-1"}, testHost, freeLoopbackRedirect(t),
		BrowserLoginOptions{Open: func(string) error { opened = true; return nil }})
	if err == nil || opened {
		t.Fatalf("err = %v, opened = %v; want a refusal before any browser", err, opened)
	}
}

func TestBrowserFlowKeepsASessionAndValidatesItsRedirect(t *testing.T) {
	browser := config.Credential{Kind: config.KindOIDC, Flow: &config.Flow{Type: config.FlowBrowser}}
	if !KeepsSession(browser) {
		t.Error("the browser flow does not keep a session")
	}
	if KeepsSession(config.Credential{Kind: config.KindOIDC, Flow: &config.Flow{Type: config.FlowFile, Path: "/t"}}) {
		t.Error("the file flow claims a session")
	}

	if err := ValidateFlow("corp", browser.Flow); err != nil {
		t.Errorf("default redirect refused: %v", err)
	}
	for _, bad := range []string{"https://example.com/cb", "http://localhost/cb", "http://10.0.0.1:80/cb"} {
		flow := &config.Flow{Type: config.FlowBrowser, RedirectURI: bad}
		if err := ValidateFlow("corp", flow); !errors.Is(err, ErrInvalidFlow) {
			t.Errorf("redirect %q: err = %v, want ErrInvalidFlow", bad, err)
		}
	}
}

func TestBrowserScopesAddWhatARefreshNeeds(t *testing.T) {
	if got := browserScopes(nil); !slices.Equal(got, []string{"openid", "offline_access"}) {
		t.Errorf("browserScopes(nil) = %v", got)
	}
	got := browserScopes([]string{"offline_access", "api://atlas"})
	if !slices.Equal(got, []string{"offline_access", "api://atlas", "openid"}) {
		t.Errorf("browserScopes = %v, want no duplicates and the server's order kept", got)
	}
}
