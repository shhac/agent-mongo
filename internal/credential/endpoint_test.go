package credential

import (
	"errors"
	"testing"

	"github.com/shhac/agent-mongo/internal/config"
)

// A pattern that will not compile must match nothing rather than panic or match
// everything: "[" survives the glob escaping and is an invalid character class.
func TestHostAllowedIgnoresAnUncompilablePattern(t *testing.T) {
	if hostAllowed("anything.example.com", []string{"a[b"}) {
		t.Error("an uncompilable pattern matched")
	}
	// A good pattern alongside a bad one still works.
	if !hostAllowed("mongo.corp.example.com", []string{"a[b", "*.corp.example.com"}) {
		t.Error("a valid pattern was skipped because another one was invalid")
	}
}

// The resolution-carrying form is what clientOptions uses; the alias-taking one
// is for callers with no resolution yet.
func TestResolutionCheckConnection(t *testing.T) {
	oidc := Resolution{
		Alias:      "corp",
		Kind:       config.KindOIDC,
		Credential: config.Credential{Flow: &config.Flow{Type: config.FlowEnvironment}},
	}
	if err := oidc.CheckConnection("mongodb://localhost:27017/app"); err == nil {
		t.Error("a plaintext endpoint was accepted")
	}
	if err := oidc.CheckConnection("mongodb+srv://c0.abc.mongodb.net/app"); err != nil {
		t.Errorf("an allowed endpoint was refused: %v", err)
	}
	err := oidc.CheckConnection("mongodb+srv://c0.abc.mongodb.net/app?tlsInsecure=true")
	if !errors.Is(err, ErrInsecureConnection) {
		t.Errorf("tlsInsecure endpoint: err = %v, want ErrInsecureConnection", err)
	}

	// SCRAM declares no endpoint policy, so every endpoint passes.
	scram := Resolution{Alias: "acme", Kind: config.KindSCRAM}
	if err := scram.CheckConnection("mongodb://anywhere.example.com/app"); err != nil {
		t.Errorf("SCRAM endpoint check = %v, want nil", err)
	}

	unknown := Resolution{Alias: "future", Kind: "x509"}
	if err := unknown.CheckConnection("mongodb+srv://c0.abc.mongodb.net/app"); err == nil {
		t.Error("a kind this build cannot drive was accepted")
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
