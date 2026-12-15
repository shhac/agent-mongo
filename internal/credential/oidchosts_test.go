package credential

import (
	"errors"
	"testing"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/testutil"
)

// The allowlist policy, separated from the check that applies it so the
// decision is testable without a config or a URI.
func TestAllowedHostsFor(t *testing.T) {
	widened := []string{"mongo.corp.example.com"}

	tests := []struct {
		name string
		flow *config.Flow
		want []string
	}{
		{
			name: "no flow falls back to the default",
			flow: nil,
			want: DefaultAllowedHosts,
		},
		{
			name: "an environment flow with no override uses the default",
			flow: &config.Flow{Type: config.FlowEnvironment, Environment: config.EnvironmentK8s},
			want: DefaultAllowedHosts,
		},
		{
			name: "an environment flow may widen",
			flow: &config.Flow{Type: config.FlowEnvironment, AllowedHosts: widened},
			want: widened,
		},
		{
			// The device flow's refresh token lives in the keychain and is
			// exactly what an agent cannot otherwise obtain, so its binding is
			// not overridable. Setting mayWidenHosts on the device flow has to
			// be a deliberate act that breaks this test.
			name: "a flow that may not widen ignores its own allowlist",
			flow: &config.Flow{Type: config.FlowType("device"), AllowedHosts: widened},
			want: DefaultAllowedHosts,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := allowedHostsFor(tt.flow)
			if len(got) != len(tt.want) {
				t.Fatalf("allowedHostsFor() = %v, want %v", got, tt.want)
			}
			for i := range tt.want {
				if got[i] != tt.want[i] {
					t.Errorf("allowedHostsFor()[%d] = %q, want %q", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestOIDCFlowStatesTheInvariant(t *testing.T) {
	t.Run("wrong kind", func(t *testing.T) {
		res := Resolution{Alias: "acme", Kind: config.KindSCRAM}
		if _, err := res.OIDCFlow(); err == nil {
			t.Error("a SCRAM resolution yielded an OIDC flow")
		}
	})

	t.Run("nil flow", func(t *testing.T) {
		// A hand-built Resolution can carry an OIDC kind with no flow; the
		// accessor exists so that is an error rather than a nil dereference.
		res := Resolution{Alias: "corp", Kind: config.KindOIDC}
		if _, err := res.OIDCFlow(); err == nil {
			t.Error("a nil flow was returned as a valid one")
		}
	})

	t.Run("resolved", func(t *testing.T) {
		res := Resolution{
			Alias:      "corp",
			Kind:       config.KindOIDC,
			Credential: config.Credential{Flow: &config.Flow{Type: config.FlowEnvironment, Environment: "k8s"}},
		}
		flow, err := res.OIDCFlow()
		if err != nil {
			t.Fatalf("OIDCFlow: %v", err)
		}
		if flow.Environment != "k8s" {
			t.Errorf("Environment = %q, want k8s", flow.Environment)
		}
	})
}

func TestSupportedFlowTypesComesFromTheValidatorTable(t *testing.T) {
	got := SupportedFlowTypes()
	if len(got) != len(flows) {
		t.Fatalf("SupportedFlowTypes() = %v, want one entry per registered flow (%d)",
			got, len(flows))
	}
	for _, name := range got {
		if _, ok := flows[config.FlowType(name)]; !ok {
			t.Errorf("SupportedFlowTypes() advertises %q, which nothing in the flows table drives", name)
		}
	}
}

func TestCheckConnectionByAliasRejectsAnUnsupportedKind(t *testing.T) {
	testutil.IsolateConfig(t)
	testutil.StageCredential(t, "future", config.Credential{Kind: "x509"})

	if err := CheckConnection("future", "mongodb+srv://c0.abc.mongodb.net/app"); !errors.Is(err, ErrUnsupportedKind) {
		t.Errorf("error = %v, want ErrUnsupportedKind", err)
	}
}
