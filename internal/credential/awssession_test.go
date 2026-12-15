package credential

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/testutil"
)

// exportDocument is what aws-vault prints for a session expiring at the given
// instant.
func exportDocument(expires time.Time) []byte {
	raw, _ := json.Marshal(map[string]any{
		"Version":         1,
		"AccessKeyId":     testAccessKey,
		"SecretAccessKey": testSecretKey,
		"SessionToken":    testToken,
		"Expiration":      expires.Format(time.RFC3339),
	})
	return raw
}

// stubAWSVault stands in for the aws-vault binary and records what it was asked.
func stubAWSVault(t *testing.T, output []byte, err error) *[]config.AWSSource {
	t.Helper()
	var calls []config.AWSSource
	prev := awsVaultExport
	awsVaultExport = func(_ context.Context, source config.AWSSource) ([]byte, error) {
		calls = append(calls, source)
		return output, err
	}
	t.Cleanup(func() { awsVaultExport = prev })
	return &calls
}

// awsFixture is an isolated config with a working keychain, a pinned clock and
// one aws-vault credential.
func awsFixture(t *testing.T) *fakeKeychain {
	t.Helper()
	isolateConfig(t)
	t.Setenv("AWS_VAULT", "")
	fake := newFakeKeychain()
	swapKeychain(t, fake)
	fixedClock(t, frozen)
	testutil.StageCredential(t, "corp", vaultCredential("prod"))
	return fake
}

func loggedInFixture(t *testing.T) *fakeKeychain {
	t.Helper()
	fake := awsFixture(t)
	stubAWSVault(t, exportDocument(frozen.Add(time.Hour)), nil)
	if _, err := LoginAWS(context.Background(), "corp"); err != nil {
		t.Fatalf("LoginAWS: %v", err)
	}
	return fake
}

func TestLoginAWSStoresTheSessionInTheKeychain(t *testing.T) {
	fake := awsFixture(t)
	testutil.StageCredential(t, "corp", config.Credential{
		Kind: config.KindAWS,
		AWS:  &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "8h"},
	})
	calls := stubAWSVault(t, exportDocument(frozen.Add(8*time.Hour)), nil)

	info, err := LoginAWS(context.Background(), "corp")
	if err != nil {
		t.Fatalf("LoginAWS: %v", err)
	}
	if !info.LoggedIn || !info.ExpiresAt.Equal(frozen.Add(8*time.Hour)) {
		t.Errorf("info = %+v, want logged in until the document's expiry", info)
	}
	if len(*calls) != 1 || (*calls)[0].Profile != "prod" || (*calls)[0].Duration != "8h" {
		t.Errorf("aws-vault was asked %+v, want one export of prod for 8h", *calls)
	}

	entry := All()["corp"]
	if entry.Session != Sentinel {
		t.Errorf("config Session = %q, want the keychain sentinel", entry.Session)
	}
	if !strings.Contains(fake.entries[sessionAccount("corp")], testSecretKey) {
		t.Error("the session did not reach the keychain")
	}
	if StorageType(entry) != StorageKeychain {
		t.Errorf("StorageType = %q, want keychain", StorageType(entry))
	}

	res, err := Resolve("corp")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	keys, stored, err := res.AWSKeys()
	if err != nil || !stored {
		t.Fatalf("AWSKeys = stored %v, err %v", stored, err)
	}
	want := AWSKeys{AccessKeyID: testAccessKey, SecretAccessKey: testSecretKey, SessionToken: testToken}
	if keys != want {
		t.Errorf("keys = %+v, want the exported ones", keys)
	}
}

// Temporary AWS keys are general AWS credentials, so there is no plaintext
// fallback: without a keychain the login is refused before aws-vault runs.
func TestLoginAWSRefusesWithoutAUsableKeychain(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*fakeKeychain)
		want    error
	}{
		{"no keychain", func(f *fakeKeychain) { f.available = false }, ErrKeychainRequired},
		{"locked keychain", func(f *fakeKeychain) { f.locked = true }, ErrKeychainLocked},
		{"a write that fails", func(f *fakeKeychain) { f.failSet[sessionAccount("corp")] = true }, ErrKeychainRequired},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := awsFixture(t)
			tt.prepare(fake)
			stubAWSVault(t, exportDocument(frozen.Add(time.Hour)), nil)

			_, err := LoginAWS(context.Background(), "corp")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if entry := All()["corp"]; entry.Session != "" {
				t.Errorf("config Session = %q, want nothing written", entry.Session)
			}
		})
	}
}

func TestLoginAWSRefusals(t *testing.T) {
	t.Run("inside an aws-vault subshell", func(t *testing.T) {
		awsFixture(t)
		t.Setenv("AWS_VAULT", "prod")
		calls := stubAWSVault(t, exportDocument(frozen.Add(time.Hour)), nil)
		if _, err := LoginAWS(context.Background(), "corp"); !errors.Is(err, ErrAWSVault) {
			t.Fatalf("err = %v, want ErrAWSVault", err)
		}
		if len(*calls) != 0 {
			t.Error("aws-vault was run anyway")
		}
	})
	t.Run("the environment source takes no login", func(t *testing.T) {
		awsFixture(t)
		testutil.StageCredential(t, "ambient", config.Credential{
			Kind: config.KindAWS, AWS: &config.AWSSource{Type: config.AWSSourceEnvironment},
		})
		if _, err := LoginAWS(context.Background(), "ambient"); err == nil {
			t.Fatal("a credential with no session was logged in")
		}
	})
	t.Run("aws-vault fails", func(t *testing.T) {
		awsFixture(t)
		stubAWSVault(t, nil, AWSVaultFailedError("prod", 1))
		if _, err := LoginAWS(context.Background(), "corp"); !errors.Is(err, ErrAWSVault) {
			t.Fatalf("err = %v, want ErrAWSVault", err)
		}
	})
	t.Run("the credential changed while aws-vault waited", func(t *testing.T) {
		awsFixture(t)
		prev := awsVaultExport
		awsVaultExport = func(context.Context, config.AWSSource) ([]byte, error) {
			testutil.StageCredential(t, "corp", vaultCredential("other"))
			return exportDocument(frozen.Add(time.Hour)), nil
		}
		t.Cleanup(func() { awsVaultExport = prev })
		if _, err := LoginAWS(context.Background(), "corp"); !errors.Is(err, ErrSessionChanged) {
			t.Fatalf("err = %v, want ErrSessionChanged", err)
		}
	})
}

// Whatever aws-vault printed is secret, including when it is wrong, so a
// refusal says what was the matter and never what the output was.
func TestParseAWSVaultExportRejectsUnusableOutput(t *testing.T) {
	source := config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"}
	document := func(edit func(map[string]any)) []byte {
		doc := map[string]any{}
		_ = json.Unmarshal(exportDocument(frozen.Add(time.Hour)), &doc)
		edit(doc)
		raw, _ := json.Marshal(doc)
		return raw
	}
	tests := []struct {
		name string
		raw  []byte
	}{
		{"not json", []byte("AWS_SECRET_ACCESS_KEY=" + testSecretKey)},
		{"another version", document(func(d map[string]any) { d["Version"] = 2 })},
		{"long-lived keys", document(func(d map[string]any) { delete(d, "SessionToken"); delete(d, "Expiration") })},
		{"no expiry", document(func(d map[string]any) { delete(d, "Expiration") })},
		{"an unreadable expiry", document(func(d map[string]any) { d["Expiration"] = "tomorrow" })},
		{"no access key", document(func(d map[string]any) { delete(d, "AccessKeyId") })},
		{"already expired", exportDocument(frozen.Add(-time.Minute))},
		{"expiring inside the leeway", exportDocument(frozen.Add(awsExpiryLeeway / 2))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fixedClock(t, frozen)
			_, err := parseAWSVaultExport(source, tt.raw)
			if !errors.Is(err, ErrAWSVault) {
				t.Fatalf("err = %v, want ErrAWSVault", err)
			}
			rendered := err.Error() + " " + errHint(t, err)
			for _, secret := range []string{testAccessKey, testSecretKey, testToken} {
				if strings.Contains(rendered, secret) {
					t.Errorf("the error carries %q: %s", secret, rendered)
				}
			}
		})
	}
}

func TestParseAWSVaultExportIgnoresExtraFields(t *testing.T) {
	fixedClock(t, frozen)
	doc := map[string]any{}
	_ = json.Unmarshal(exportDocument(frozen.Add(time.Hour)), &doc)
	doc["AccountId"] = "123456789012"
	raw, _ := json.Marshal(doc)
	if _, err := parseAWSVaultExport(config.AWSSource{Profile: "prod"}, raw); err != nil {
		t.Fatalf("err = %v, want the document accepted", err)
	}
}

func TestAWSKeysRefusesASessionItCannotUse(t *testing.T) {
	t.Run("nobody has logged in", func(t *testing.T) {
		awsFixture(t)
		res, err := Resolve("corp")
		if err != nil {
			t.Fatalf("Resolve: %v", err)
		}
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("err = %v, want ErrNotLoggedIn", err)
		}
		if err := res.RequireSession(); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("RequireSession = %v, want ErrNotLoggedIn", err)
		}
	})
	t.Run("expired", func(t *testing.T) {
		loggedInFixture(t)
		fixedClock(t, frozen.Add(time.Hour))
		res, _ := Resolve("corp")
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrSessionExpired) {
			t.Fatalf("err = %v, want ErrSessionExpired", err)
		}
	})
	t.Run("inside the leeway", func(t *testing.T) {
		loggedInFixture(t)
		fixedClock(t, frozen.Add(time.Hour-awsExpiryLeeway/2))
		res, _ := Resolve("corp")
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrSessionExpired) {
			t.Fatalf("err = %v, want ErrSessionExpired", err)
		}
	})
	t.Run("the profile changed after login", func(t *testing.T) {
		loggedInFixture(t)
		entry := All()["corp"]
		entry.AWS.Profile = "admin"
		testutil.StageCredential(t, "corp", entry)
		res, _ := Resolve("corp")
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("err = %v, want the session refused", err)
		}
	})
	t.Run("the allowlist was widened after login", func(t *testing.T) {
		loggedInFixture(t)
		entry := All()["corp"]
		entry.AWS.AllowedHosts = []string{"evil.example.com"}
		testutil.StageCredential(t, "corp", entry)
		res, _ := Resolve("corp")
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrNotLoggedIn) {
			t.Fatalf("err = %v, want the session refused", err)
		}
	})
	t.Run("a session written into config.json by hand", func(t *testing.T) {
		awsFixture(t)
		entry := vaultCredential("prod")
		entry.Session = `{"access_key_id":"a","secret_access_key":"b","session_token":"c"}`
		testutil.StageCredential(t, "corp", entry)
		if _, err := Resolve("corp"); !errors.Is(err, ErrKeychainRequired) {
			t.Fatalf("err = %v, want ErrKeychainRequired", err)
		}
	})
	t.Run("a corrupt keychain entry", func(t *testing.T) {
		fake := loggedInFixture(t)
		fake.entries[sessionAccount("corp")] = "not json"
		res, _ := Resolve("corp")
		if _, _, err := res.AWSKeys(); !errors.Is(err, ErrSessionExpired) {
			t.Fatalf("err = %v, want the corrupt session refused", err)
		}
	})
}

// The environment source has no keys of its own to give: the driver finds them.
func TestAWSKeysLeavesTheEnvironmentSourceToTheDriver(t *testing.T) {
	awsFixture(t)
	testutil.StageCredential(t, "ambient", config.Credential{
		Kind: config.KindAWS, AWS: &config.AWSSource{Type: config.AWSSourceEnvironment},
	})
	res, err := Resolve("ambient")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if _, stored, err := res.AWSKeys(); err != nil || stored {
		t.Fatalf("AWSKeys = stored %v, err %v; want neither", stored, err)
	}
	if err := res.RequireSession(); err != nil {
		t.Errorf("RequireSession = %v, want nil", err)
	}
}

func TestDescribeAndClearAWSSession(t *testing.T) {
	fake := loggedInFixture(t)

	info := DescribeSession("corp", All()["corp"])
	if !info.LoggedIn || !info.ExpiresAt.Equal(frozen.Add(time.Hour)) || info.SessionExpired() {
		t.Errorf("info = %+v, want a live session", info)
	}

	if err := ClearSession("corp"); err != nil {
		t.Fatalf("ClearSession: %v", err)
	}
	if _, found := fake.entries[sessionAccount("corp")]; found {
		t.Error("the session is still in the keychain after logout")
	}
	entry := All()["corp"]
	if entry.Session != "" || entry.AWS == nil {
		t.Errorf("entry = %+v, want the session gone and the source kept", entry)
	}
	if DescribeSession("corp", entry).LoggedIn {
		t.Error("still described as logged in after logout")
	}
}

// Re-adding a credential replaces it. Its predecessor's keys must not stay in
// the keychain where a hand-edited sentinel could reach them again.
func TestReAddingAnAWSCredentialDropsItsSession(t *testing.T) {
	fake := loggedInFixture(t)

	if _, err := Store("corp", vaultCredential("admin")); err != nil {
		t.Fatalf("Store: %v", err)
	}
	if _, found := fake.entries[sessionAccount("corp")]; found {
		t.Error("the old session is still in the keychain")
	}
	if entry := All()["corp"]; entry.Session != "" {
		t.Errorf("config Session = %q, want none", entry.Session)
	}
}

func TestRemoveErasesAnAWSSession(t *testing.T) {
	fake := loggedInFixture(t)
	if err := Remove("corp"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, found := fake.entries[sessionAccount("corp")]; found {
		t.Error("the session outlived its credential")
	}
}

// The command line is the security-relevant part of the login: fixed apart from
// two validated values, with the profile after "--" so it cannot be a flag.
func TestAWSVaultArgs(t *testing.T) {
	tests := []struct {
		name   string
		source config.AWSSource
		want   []string
	}{
		{
			name:   "profile only",
			source: config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"},
			want:   []string{"export", "--format=json", "--", "prod"},
		},
		{
			name:   "with a duration",
			source: config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "8h"},
			want:   []string{"export", "--format=json", "--duration=8h", "--", "prod"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := awsVaultArgs(tt.source); !slices.Equal(got, tt.want) {
				t.Errorf("args = %q, want %q", got, tt.want)
			}
		})
	}
}

// The real exec seam, against a stand-in binary: stdout is what comes back, a
// failing exit is ErrAWSVault, and so is a host without aws-vault at all.
func TestAWSVaultExportRunsTheBinary(t *testing.T) {
	source := config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"}
	fakeBinary := func(t *testing.T, script string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "aws-vault"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
	}

	t.Run("stdout is returned", func(t *testing.T) {
		fakeBinary(t, `echo "$*"`)
		got, err := awsVaultExport(context.Background(), source)
		if err != nil {
			t.Fatalf("awsVaultExport: %v", err)
		}
		if strings.TrimSpace(string(got)) != "export --format=json -- prod" {
			t.Errorf("the binary saw %q", got)
		}
	})
	t.Run("a failing exit", func(t *testing.T) {
		fakeBinary(t, `echo "`+testSecretKey+`"; exit 3`)
		_, err := awsVaultExport(context.Background(), source)
		if !errors.Is(err, ErrAWSVault) || !strings.Contains(err.Error(), "exit 3") {
			t.Fatalf("err = %v, want ErrAWSVault naming exit 3", err)
		}
		if strings.Contains(err.Error()+errHint(t, err), testSecretKey) {
			t.Error("the error carries what aws-vault printed")
		}
	})
	t.Run("no aws-vault on PATH", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		if _, err := awsVaultExport(context.Background(), source); !errors.Is(err, ErrAWSVault) {
			t.Fatalf("err = %v, want ErrAWSVault", err)
		}
	})
}

// `credential list` must agree with what a query would find: a session that
// AWSKeys refuses is not one to describe as logged in.
func TestDescribeAWSSessionMatchesWhatAQueryWouldFind(t *testing.T) {
	t.Run("the recipe changed after login", func(t *testing.T) {
		loggedInFixture(t)
		entry := All()["corp"]
		entry.AWS.AllowedHosts = []string{"db.corp.example"}
		testutil.StageCredential(t, "corp", entry)
		if DescribeSession("corp", All()["corp"]).LoggedIn {
			t.Error("a session from another recipe reads as logged in")
		}
	})
	t.Run("a corrupt keychain entry", func(t *testing.T) {
		fake := loggedInFixture(t)
		fake.entries[sessionAccount("corp")] = "not json"
		if DescribeSession("corp", All()["corp"]).LoggedIn {
			t.Error("a corrupt session reads as logged in")
		}
	})
}

func TestAWSSessionExpiryBoundary(t *testing.T) {
	tests := []struct {
		name      string
		remaining time.Duration
		usable    bool
	}{
		{"exactly the leeway left", awsExpiryLeeway, false},
		{"a second more than the leeway", awsExpiryLeeway + time.Second, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loggedInFixture(t)
			fixedClock(t, frozen.Add(time.Hour-tt.remaining))
			res, err := Resolve("corp")
			if err != nil {
				t.Fatalf("Resolve: %v", err)
			}
			_, _, err = res.AWSKeys()
			if tt.usable && err != nil {
				t.Fatalf("err = %v, want the session used", err)
			}
			if !tt.usable && !errors.Is(err, ErrSessionExpired) {
				t.Fatalf("err = %v, want ErrSessionExpired", err)
			}
		})
	}
}

// The keys sit flat in the stored document. Pinned because a session written
// by one build is read by the next.
func TestAWSSessionStoredShape(t *testing.T) {
	fake := loggedInFixture(t)
	var stored map[string]any
	if err := json.Unmarshal([]byte(fake.entries[sessionAccount("corp")]), &stored); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"access_key_id", "secret_access_key", "session_token", "expires_at", "profile", "allowed_hosts"} {
		if _, ok := stored[key]; !ok {
			t.Errorf("stored session has no %q: keys %v", key, slices.Sorted(maps.Keys(stored)))
		}
	}
}
