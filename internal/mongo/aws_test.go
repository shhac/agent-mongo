package mongo

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/testutil"
)

const atlasURI = "mongodb+srv://c0.abc.mongodb.net/app"

// vaultResolution is an aws-vault credential as it resolves once someone has
// logged in: the session JSON is what the keychain would have returned.
func vaultResolution(t *testing.T, expires time.Time) credential.Resolution {
	t.Helper()
	session, err := json.Marshal(credential.AWSSession{
		AWSKeys: credential.AWSKeys{
			AccessKeyID: "ASIAEXAMPLE", SecretAccessKey: "secret", SessionToken: "token",
		},
		ExpiresAt:    expires,
		Profile:      "prod",
		AllowedHosts: credential.DefaultAWSAllowedHosts,
	})
	if err != nil {
		t.Fatal(err)
	}
	return credential.Resolution{
		Alias: "corp",
		Kind:  config.KindAWS,
		Credential: config.Credential{
			Kind:    config.KindAWS,
			AWS:     &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"},
			Session: string(session),
		},
	}
}

func TestAWSCredentialHandsOverStoredKeysAsStaticOnes(t *testing.T) {
	cred, err := awsCredential(vaultResolution(t, time.Now().Add(time.Hour)))
	if err != nil {
		t.Fatalf("awsCredential: %v", err)
	}
	if cred.AuthMechanism != "MONGODB-AWS" || cred.AuthSource != "$external" {
		t.Errorf("mechanism %q on %q, want MONGODB-AWS on $external", cred.AuthMechanism, cred.AuthSource)
	}
	if cred.Username != "ASIAEXAMPLE" || cred.Password != "secret" || !cred.PasswordSet {
		t.Errorf("static keys = %q / set %v, want the stored pair", cred.Username, cred.PasswordSet)
	}
	if cred.AuthMechanismProperties["AWS_SESSION_TOKEN"] != "token" {
		t.Errorf("props = %v, want the session token", cred.AuthMechanismProperties)
	}
	// A custom provider is a link in the driver's chain, and a link that fails
	// is skipped in favour of the host's own identity.
	if cred.AWSCredentialsProvider != nil {
		t.Error("a credentials provider was set; stored keys must be static")
	}
	if err := options.Client().ApplyURI("mongodb://c0.abc.mongodb.net/app?tls=true").SetAuth(cred).Validate(); err != nil {
		t.Errorf("the driver rejects this credential: %v", err)
	}
}

// The failure that matters: a session that cannot be used must stop the
// connection, not leave the driver to authenticate as whoever the host is.
func TestAWSCredentialFailsClosedOnAnUnusableSession(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIAAMBIENT")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ambient-secret")

	res := vaultResolution(t, time.Now().Add(-time.Minute))
	if _, err := awsCredential(res); !errors.Is(err, credential.ErrSessionExpired) {
		t.Fatalf("expired session: err = %v, want ErrSessionExpired", err)
	}
	if _, err := applyAuth(options.Client(), config.Connection{ConnectionString: atlasURI}, res); err == nil {
		t.Fatal("applyAuth produced client options for an expired session")
	}

	res.Credential.Session = ""
	if _, err := awsCredential(res); !errors.Is(err, credential.ErrNotLoggedIn) {
		t.Fatalf("no session: err = %v, want ErrNotLoggedIn", err)
	}
}

func TestAWSCredentialLeavesTheEnvironmentSourceToTheDriver(t *testing.T) {
	cred, err := awsCredential(credential.Resolution{
		Alias: "ambient",
		Kind:  config.KindAWS,
		Credential: config.Credential{
			Kind: config.KindAWS, AWS: &config.AWSSource{Type: config.AWSSourceEnvironment},
		},
	})
	if err != nil {
		t.Fatalf("awsCredential: %v", err)
	}
	if cred.AuthMechanism != "MONGODB-AWS" || cred.AuthSource != "$external" {
		t.Errorf("mechanism %q on %q, want MONGODB-AWS on $external", cred.AuthMechanism, cred.AuthSource)
	}
	if cred.Username != "" || cred.PasswordSet || len(cred.AuthMechanismProperties) != 0 {
		t.Errorf("cred = %+v, want nothing static so the driver's chain runs", cred)
	}
}

func storeAmbientAWS(t *testing.T) {
	t.Helper()
	_, err := credential.Store("ambient", config.Credential{
		Kind: config.KindAWS, AWS: &config.AWSSource{Type: config.AWSSourceEnvironment},
	})
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
}

// The connection string needs no auth parameters: the credential is what says
// how the connection authenticates.
func TestClientOptionsAppliesAnAWSCredential(t *testing.T) {
	testutil.IsolateConfig(t)
	storeAmbientAWS(t)

	opts, err := clientOptions(config.Connection{ConnectionString: atlasURI, Credential: "ambient"}, ConnectOpts{})
	if err != nil {
		t.Fatalf("clientOptions: %v", err)
	}
	if opts.Auth == nil || opts.Auth.AuthMechanism != "MONGODB-AWS" {
		t.Fatalf("auth = %+v, want MONGODB-AWS", opts.Auth)
	}
}

func TestClientOptionsHoldsAnAWSCredentialToItsEndpointPolicy(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want error
	}{
		{"another host", "mongodb://evil.example.com/app?tls=true", credential.ErrHostNotAllowed},
		{"plaintext", "mongodb://c0.abc.mongodb.net/app", credential.ErrInsecureConnection},
		{"unverified tls", atlasURI + "?tlsInsecure=true", credential.ErrInsecureConnection},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.IsolateConfig(t)
			storeAmbientAWS(t)
			_, err := clientOptions(config.Connection{ConnectionString: tt.uri, Credential: "ambient"}, ConnectOpts{})
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

// Before the aws kind existed this was the only way to use MONGODB-AWS, and it
// ran with no endpoint check at all.
func TestClientOptionsRefusesAMechanismWithoutItsCredentialKind(t *testing.T) {
	tests := []struct {
		name string
		conn config.Connection
	}{
		{"MONGODB-AWS from the URI alone", config.Connection{
			ConnectionString: "mongodb://evil.example.com/app?authMechanism=MONGODB-AWS&authSource=%24external",
		}},
		{"MONGODB-OIDC from the URI alone", config.Connection{
			ConnectionString: "mongodb://evil.example.com/app?authMechanism=MONGODB-OIDC&authMechanismProperties=ENVIRONMENT:k8s",
		}},
		{"MONGODB-AWS with a SCRAM credential", config.Connection{
			ConnectionString: "mongodb://evil.example.com/app?authMechanism=MONGODB-AWS",
			Credential:       "acme",
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.IsolateConfig(t)
			if _, err := credential.Store("acme", config.Credential{Username: "AKIAEXAMPLE", Password: "secret"}); err != nil {
				t.Fatalf("Store: %v", err)
			}
			_, err := clientOptions(tt.conn, ConnectOpts{})
			if !errors.Is(err, credential.ErrMechanismNeedsCredential) {
				t.Fatalf("err = %v, want ErrMechanismNeedsCredential", err)
			}
		})
	}
}
