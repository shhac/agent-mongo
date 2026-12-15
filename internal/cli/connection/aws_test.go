package connection

import (
	"errors"
	"testing"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/testutil"
)

func storeAWSCredential(t *testing.T, alias string) {
	t.Helper()
	_, err := credential.Store(alias, config.Credential{
		Kind: config.KindAWS, AWS: &config.AWSSource{Type: config.AWSSourceEnvironment},
	})
	if err != nil {
		t.Fatalf("Store: %v", err)
	}
}

// The wire-up half of the rule that a mechanism needs a credential of its own
// kind: caught while the person is still looking at the connection string, not
// only at connect.
func TestAddHoldsAMechanismToItsCredentialKind(t *testing.T) {
	const awsURI = "mongodb+srv://c0.abc.mongodb.net/app?authMechanism=MONGODB-AWS&authSource=%24external"
	tests := []struct {
		name string
		args []string
		want error
	}{
		{"MONGODB-AWS with no credential", []string{awsURI}, credential.ErrMechanismNeedsCredential},
		{
			"MONGODB-OIDC with no credential",
			[]string{"mongodb+srv://c0.abc.mongodb.net/app?authMechanism=MONGODB-OIDC"},
			credential.ErrMechanismNeedsCredential,
		},
		{"MONGODB-AWS with an aws credential", []string{awsURI, "--credential", "corp"}, nil},
		{
			"an aws credential needs no mechanism in the URI",
			[]string{"mongodb+srv://c0.abc.mongodb.net/app", "--credential", "corp"}, nil,
		},
		{
			"an aws credential is held to its allowlist",
			[]string{"mongodb://evil.example.com/app?tls=true", "--credential", "corp"},
			credential.ErrHostNotAllowed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.IsolateConfig(t)
			storeAWSCredential(t, "corp")

			_, err := execute(t, append([]string{"connection", "add", "prod"}, tt.args...)...)
			if tt.want == nil && err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if _, added := config.GetConnection("prod"); added != (tt.want == nil) {
				t.Errorf("connection written = %v, want %v", added, tt.want == nil)
			}
		})
	}
}

func TestUpdateHoldsAnAWSCredentialToItsAllowlist(t *testing.T) {
	testutil.IsolateConfig(t)
	storeAWSCredential(t, "corp")
	if _, err := execute(t, "connection", "add", "onprem", "mongodb://db.corp.example/app?tls=true"); err != nil {
		t.Fatalf("add: %v", err)
	}
	_, err := execute(t, "connection", "update", "onprem", "--credential", "corp")
	if !errors.Is(err, credential.ErrHostNotAllowed) {
		t.Fatalf("err = %v, want ErrHostNotAllowed", err)
	}
}
