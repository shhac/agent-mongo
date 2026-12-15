package credential

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/testutil"
)

const (
	testAccessKey = "ASIAEXAMPLEACCESSKEY"
	testSecretKey = "secret/key+that+must+never+be+printed"
	testToken     = "session-token-that-must-never-be-printed"
)

func vaultCredential(profile string) config.Credential {
	return config.Credential{
		Kind: config.KindAWS,
		AWS:  &config.AWSSource{Type: config.AWSSourceVault, Profile: profile},
	}
}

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

func TestValidateAWSSource(t *testing.T) {
	tests := []struct {
		name    string
		source  *config.AWSSource
		wantErr bool
	}{
		{"environment alone", &config.AWSSource{Type: config.AWSSourceEnvironment}, false},
		{"environment with hosts", &config.AWSSource{Type: config.AWSSourceEnvironment, AllowedHosts: []string{"db.corp.example"}}, false},
		{"environment takes no profile", &config.AWSSource{Type: config.AWSSourceEnvironment, Profile: "prod"}, true},
		{"environment takes no duration", &config.AWSSource{Type: config.AWSSourceEnvironment, Duration: "1h"}, true},
		{"vault with a profile", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"}, false},
		{"vault with an sso-style profile", &config.AWSSource{Type: config.AWSSourceVault, Profile: "corp/Prod.ReadOnly@123"}, false},
		{"vault needs a profile", &config.AWSSource{Type: config.AWSSourceVault}, true},
		{"a profile that reads as a flag", &config.AWSSource{Type: config.AWSSourceVault, Profile: "--no-session"}, true},
		{"a profile with a space", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod --debug"}, true},
		{"a duration in range", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "8h"}, false},
		{"a duration too short", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "5m"}, true},
		{"a duration too long", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "13h"}, true},
		{"a duration that is not one", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "--debug"}, true},
		{"an unknown source", &config.AWSSource{Type: "sdk"}, true},
		{"no source", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateAWSSource("corp", tt.source)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, ErrInvalidAWSSource) {
				t.Errorf("err = %v, want ErrInvalidAWSSource", err)
			}
		})
	}
}

func TestAWSEndpointPolicy(t *testing.T) {
	widened := &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", AllowedHosts: []string{"db.corp.example"}}
	tests := []struct {
		name   string
		source *config.AWSSource
		uri    string
		want   error
	}{
		{"atlas over srv", nil, "mongodb+srv://c0.abc.mongodb.net/app", nil},
		{"plaintext", nil, "mongodb://c0.abc.mongodb.net/app", ErrInsecureConnection},
		{"unverified tls", nil, "mongodb+srv://c0.abc.mongodb.net/app?tlsInsecure=true", ErrInsecureConnection},
		{"another host", nil, "mongodb://evil.example.com/app?tls=true", ErrHostNotAllowed},
		{"loopback is not a default", nil, "mongodb://localhost/app?tls=true", ErrHostNotAllowed},
		{"one stray seed", nil, "mongodb://c0.abc.mongodb.net,evil.example.com/app?tls=true", ErrHostNotAllowed},
		{"a widened list admits its host", widened, "mongodb://db.corp.example/app?tls=true", nil},
		{"a widened list replaces the default", widened, "mongodb+srv://c0.abc.mongodb.net/app", ErrHostNotAllowed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			source := tt.source
			if source == nil {
				source = &config.AWSSource{Type: config.AWSSourceEnvironment}
			}
			res := Resolution{Alias: "corp", Kind: config.KindAWS, Credential: config.Credential{AWS: source}}
			err := res.CheckConnection(tt.uri)
			if tt.want == nil && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// The driver will run MONGODB-AWS or MONGODB-OIDC from the URI alone, on
// whatever identity the host has, which is a way past the allowlist unless the
// mechanism is tied to the kind that carries one.
func TestMechanismNeedsItsOwnKind(t *testing.T) {
	const awsURI = "mongodb+srv://c0.abc.mongodb.net/app?authMechanism=MONGODB-AWS"
	const oidcURI = "mongodb+srv://c0.abc.mongodb.net/app?authmechanism=mongodb-oidc"

	if err := CheckUncredentialedConnection(awsURI); !errors.Is(err, ErrMechanismNeedsCredential) {
		t.Errorf("MONGODB-AWS with no credential: err = %v", err)
	}
	if err := CheckUncredentialedConnection(oidcURI); !errors.Is(err, ErrMechanismNeedsCredential) {
		t.Errorf("MONGODB-OIDC with no credential: err = %v", err)
	}
	if err := CheckUncredentialedConnection("mongodb://localhost/app?authMechanism=SCRAM-SHA-256"); err != nil {
		t.Errorf("SCRAM with no credential: err = %v, want nil", err)
	}

	scram := Resolution{Alias: "acme", Kind: config.KindSCRAM}
	if err := scram.CheckConnection(awsURI); !errors.Is(err, ErrMechanismNeedsCredential) {
		t.Errorf("MONGODB-AWS with a SCRAM credential: err = %v", err)
	}
	aws := Resolution{Alias: "corp", Kind: config.KindAWS, Credential: vaultCredential("prod")}
	if err := aws.CheckConnection(awsURI); err != nil {
		t.Errorf("MONGODB-AWS with an AWS credential: err = %v, want nil", err)
	}
	if err := aws.CheckConnection(oidcURI); !errors.Is(err, ErrMechanismNeedsCredential) {
		t.Errorf("MONGODB-OIDC with an AWS credential: err = %v", err)
	}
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
