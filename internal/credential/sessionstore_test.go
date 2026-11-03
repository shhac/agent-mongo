package credential

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	oauthclient "github.com/shhac/lib-agent-oauth-client"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/testutil"
)

func expiredSession(issuer string) Session {
	session := liveSession(issuer)
	session.ExpiresAt = frozen.Add(-time.Minute)
	return session
}

// An agent runs commands in parallel as a matter of course. With a provider
// that rotates refresh tokens each one is good once, so unless refreshes are
// serialized every racer but one presents a spent token and is told to log in
// again — and some providers revoke the whole session on seeing that.
func TestDeviceFlowRefreshesOnceUnderConcurrency(t *testing.T) {
	idp := useMockIDP(t, frozen)
	idp.RotateRefresh = true
	idp.RefreshToken = "refresh-0"
	res := deviceResolution(t, expiredSession(idp.Issuer()))

	const racers = 20
	tokens := make([]string, racers)
	errs := make([]error, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tokens[i], errs[i] = res.AccessToken(context.Background(), testHost)
		}()
	}
	wg.Wait()

	for i := range racers {
		if errs[i] != nil {
			t.Fatalf("racer %d: %v", i, errs[i])
		}
		if tokens[i] != tokens[0] {
			t.Fatalf("racer %d got %q, racer 0 got %q", i, tokens[i], tokens[0])
		}
	}
	if n := idp.RefreshCount(); n != 1 {
		t.Fatalf("%d refreshes, want exactly 1", n)
	}
	stored, err := storedSession("corp", config.Read().Credentials["corp"])
	if err != nil || stored.AccessToken != tokens[0] || stored.Host != testHost {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
}

// A login or logout that lands while a refresh is in flight wins: writing the
// refresh result over it would resurrect a session someone just ended, or
// replace the one they just obtained.
func TestSessionStoreDiscardsARefreshOfAReplacedSession(t *testing.T) {
	fixedClock(t, frozen)
	deviceResolution(t, expiredSession("https://idp.example.com"))

	store := newSessionStore("corp", testHost)
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}

	replacement := liveSession("https://idp.example.com")
	replacement.AccessToken, replacement.RefreshToken = "new-login", "refresh-new"
	if err := SaveSession("corp", replacement); err != nil {
		t.Fatal(err)
	}

	renewed := loaded
	renewed.AccessToken = "from-the-stale-refresh"
	if err := store.Save(renewed); !errors.Is(err, ErrSessionChanged) {
		t.Fatalf("Save err = %v, want ErrSessionChanged", err)
	}
	stored, _ := storedSession("corp", config.Read().Credentials["corp"])
	if stored.AccessToken != "new-login" {
		t.Fatalf("the new login was overwritten: %+v", stored)
	}

	if err := ClearSession("corp"); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(renewed); !errors.Is(err, ErrSessionChanged) && !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("Save after logout err = %v", err)
	}
	if _, err := storedSession("corp", config.Read().Credentials["corp"]); !errors.Is(err, ErrNotLoggedIn) {
		t.Fatalf("a logged-out session came back: %v", err)
	}
}

// Save changes the session and nothing else: an edit made to the rest of the
// credential while the refresh ran survives it.
func TestSessionStoreSaveKeepsConcurrentEdits(t *testing.T) {
	fixedClock(t, frozen)
	deviceResolution(t, expiredSession("https://idp.example.com"))

	store := newSessionStore("corp", testHost)
	loaded, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	err = config.Update(func(cfg *config.Config) error {
		entry := cfg.Credentials["corp"]
		flow := *entry.Flow
		flow.AllowedHosts = []string{"*.corp.example.com"}
		entry.Flow = &flow
		cfg.SetCredential("corp", entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	loaded.AccessToken = "renewed"
	if err := store.Save(loaded); err != nil {
		t.Fatal(err)
	}
	entry := config.Read().Credentials["corp"]
	if hosts := entry.Flow.AllowedHosts; len(hosts) != 1 || hosts[0] != "*.corp.example.com" {
		t.Errorf("AllowedHosts = %v, want the concurrent edit kept", hosts)
	}
	stored, _ := storedSession("corp", entry)
	if stored.AccessToken != "renewed" || stored.Host != testHost {
		t.Errorf("stored = %+v", stored)
	}
}

// The binding is checked on what is read inside the lock, not only on the copy
// the caller resolved: a login against another deployment can replace the
// session in between.
func TestSessionStoreChecksTheHostOnEveryLoad(t *testing.T) {
	fixedClock(t, frozen)
	deviceResolution(t, liveSession("https://idp.example.com"))
	other := liveSession("https://idp.example.com")
	other.Host = "attacker.example.net"
	if err := SaveSession("corp", other); err != nil {
		t.Fatal(err)
	}

	if _, err := newSessionStore("corp", testHost).Load(); !errors.Is(err, ErrSessionHostMismatch) {
		t.Fatalf("Load err = %v, want ErrSessionHostMismatch", err)
	}
}

// A keychain-backed session behind a locked keychain is neither "not logged
// in" — logging in again would not help — nor a reason to move the refreshed
// session into config.json.
func TestLockedKeychainIsReportedAndNeverDowngradesToPlaintext(t *testing.T) {
	testutil.IsolateConfig(t)
	fixedClock(t, frozen)
	fake := newFakeKeychain()
	swapKeychain(t, fake)
	testutil.StageCredential(t, "corp", config.Credential{Kind: config.KindOIDC, Flow: &config.Flow{Type: config.FlowDevice}})
	if err := SaveSession("corp", expiredSession("https://idp.example.com")); err != nil {
		t.Fatal(err)
	}
	if got := config.Read().Credentials["corp"].Session; got != Sentinel {
		t.Fatalf("session stored as %q, want it in the keychain", got)
	}

	fake.locked = true
	res := Resolution{Alias: "corp", Kind: config.KindOIDC, Credential: config.Read().Credentials["corp"]}
	if _, err := res.AccessToken(context.Background(), testHost); !errors.Is(err, ErrKeychainLocked) {
		t.Fatalf("AccessToken err = %v, want ErrKeychainLocked", err)
	}

	err := SaveSession("corp", liveSession("https://idp.example.com"))
	if !errors.Is(err, ErrKeychainLocked) {
		t.Fatalf("SaveSession err = %v, want ErrKeychainLocked", err)
	}
	if got := config.Read().Credentials["corp"].Session; got != Sentinel || strings.Contains(got, "token") {
		t.Fatalf("a locked keychain moved the session into config.json: %q", got)
	}
}

// The same holds for any kind's secret: a locked keychain is not the same as no
// keychain, so a password is not written to config.json either.
func TestLockedKeychainRefusesToStoreAPasswordInPlaintext(t *testing.T) {
	testutil.IsolateConfig(t)
	fake := newFakeKeychain()
	fake.locked = true
	swapKeychain(t, fake)

	_, err := Store("db", config.Credential{Username: "u", Password: "hunter2-zdMk3q"})
	if !errors.Is(err, ErrKeychainLocked) {
		t.Fatalf("Store err = %v, want ErrKeychainLocked", err)
	}
	if _, ok := config.Read().Credentials["db"]; ok {
		t.Fatal("the credential was stored despite the refusal")
	}
}

var _ oauthclient.Store = (*sessionStore)(nil)
