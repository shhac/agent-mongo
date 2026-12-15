package credential

import (
	"errors"
	"io"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	out "github.com/shhac/lib-agent-output"

	"github.com/shhac/agent-mongo/internal/cli/shared"
	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/testutil"
)

func runCredential(t *testing.T, args ...string) error {
	t.Helper()
	root := &cobra.Command{Use: "agent-mongo"}
	Register(root, func() *shared.GlobalFlags { return &shared.GlobalFlags{} })
	root.SetArgs(append([]string{"credential"}, args...))
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	return root.Execute()
}

func TestAddAWSStoresTheSource(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want config.AWSSource
	}{
		{
			name: "aws alone is the environment source",
			args: []string{"corp", "--aws"},
			want: config.AWSSource{Type: config.AWSSourceEnvironment},
		},
		{
			name: "aws-vault names a profile",
			args: []string{"corp", "--aws", "--aws-vault", "prod"},
			want: config.AWSSource{Type: config.AWSSourceVault, Profile: "prod"},
		},
		{
			name: "duration and hosts are carried",
			args: []string{"corp", "--aws", "--aws-vault", "prod", "--duration", "8h", "--allowed-hosts", "db.corp.example"},
			want: config.AWSSource{
				Type: config.AWSSourceVault, Profile: "prod", Duration: "8h",
				AllowedHosts: []string{"db.corp.example"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.IsolateConfig(t)
			if err := runAdd(t, "", tt.args...); err != nil {
				t.Fatalf("Execute() error = %v", err)
			}
			entry := credstore.All()["corp"]
			if entry.ResolvedKind() != config.KindAWS || entry.AWS == nil {
				t.Fatalf("entry = %+v, want an aws credential", entry)
			}
			got := *entry.AWS
			if got.Type != tt.want.Type || got.Profile != tt.want.Profile || got.Duration != tt.want.Duration ||
				strings.Join(got.AllowedHosts, ",") != strings.Join(tt.want.AllowedHosts, ",") {
				t.Errorf("source = %+v, want %+v", got, tt.want)
			}
			if entry.Username != "" || entry.Password != "" || entry.Session != "" {
				t.Errorf("entry = %+v, want nothing secret stored", entry)
			}
		})
	}
}

func TestAddAWSRejectsFlagsThatDoNotBelong(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantHint string
	}{
		{"aws-vault without the selector", []string{"corp", "--aws-vault", "prod"}, "--aws"},
		{"duration without the selector", []string{"corp", "--duration", "8h"}, "--aws"},
		{"both selectors", []string{"corp", "--aws", "--oidc", "--device"}, ""},
		{"a password", []string{"corp", "--aws", "--password", "s3cret"}, "--password"},
		{"an oidc flag", []string{"corp", "--aws", "--environment", "k8s"}, "--environment"},
		{"an aws flag on oidc", []string{"corp", "--oidc", "--device", "--aws-vault", "prod"}, "--aws-vault"},
		{"duration on the environment source", []string{"corp", "--aws", "--duration", "8h"}, ""},
		{"a profile that reads as a flag", []string{"corp", "--aws", "--aws-vault=--no-session"}, ""},
		{"allowed-hosts on scram", []string{"corp", "--username", "u", "--allowed-hosts", "x"}, "--oidc or --aws"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.IsolateConfig(t)
			err := runAdd(t, "", tt.args...)
			if err == nil {
				t.Fatal("the flags were accepted")
			}
			var oerr *out.Error
			if !out.As(err, &oerr) {
				t.Fatalf("error = %v, want the family error contract", err)
			}
			if !strings.Contains(oerr.Hint, tt.wantHint) {
				t.Errorf("hint = %q, want it to mention %q", oerr.Hint, tt.wantHint)
			}
			if _, ok := credstore.All()["corp"]; ok {
				t.Error("a credential was written anyway")
			}
		})
	}
}

func TestListRendersAnAWSCredential(t *testing.T) {
	testutil.IsolateConfig(t)
	if err := runAdd(t, "", "corp", "--aws", "--aws-vault", "prod", "--duration", "8h"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := runAdd(t, "", "ambient", "--aws"); err != nil {
		t.Fatalf("add: %v", err)
	}

	rows := map[string]map[string]any{}
	for _, row := range runList(t) {
		rows[row["name"].(string)] = row
	}

	corp := rows["corp"]
	if corp["kind"] != "aws" || corp["source"] != "aws-vault" || corp["profile"] != "prod" || corp["duration"] != "8h" {
		t.Errorf("corp row = %v, want its source recipe", corp)
	}
	if corp["loggedIn"] != false {
		t.Errorf("corp loggedIn = %v, want false before any login", corp["loggedIn"])
	}
	if _, has := corp["password"]; has {
		t.Error("an aws row carries a password field")
	}

	ambient := rows["ambient"]
	if ambient["source"] != "environment" {
		t.Errorf("ambient row = %v, want the environment source", ambient)
	}
	if _, has := ambient["loggedIn"]; has {
		t.Error("the environment source reports a login state it cannot have")
	}
}

// With no keychain there is nowhere an AWS session is allowed to go, so the
// login stops before aws-vault is run.
func TestLoginAWSNeedsAKeychain(t *testing.T) {
	testutil.IsolateConfig(t)
	if err := runAdd(t, "", "corp", "--aws", "--aws-vault", "prod"); err != nil {
		t.Fatalf("add: %v", err)
	}
	err := runCredential(t, "login", "corp")
	if !errors.Is(err, credstore.ErrKeychainRequired) {
		t.Fatalf("err = %v, want ErrKeychainRequired", err)
	}
	var oerr *out.Error
	if !out.As(err, &oerr) || oerr.FixableBy != out.FixableByHuman {
		t.Errorf("error = %+v, want fixable by a human", oerr)
	}
}

// An AWS login needs no connection: the keys come from AWS, not from the
// deployment, so the connection lookup an OIDC login does must not run.
func TestLoginAWSEnvironmentSourceIsRefusedWithoutAConnection(t *testing.T) {
	testutil.IsolateConfig(t)
	if err := runAdd(t, "", "ambient", "--aws"); err != nil {
		t.Fatalf("add: %v", err)
	}
	err := runCredential(t, "login", "ambient")
	if err == nil || !strings.Contains(err.Error(), "does not take a login") {
		t.Fatalf("err = %v, want the no-login refusal", err)
	}
}

func TestLogoutRefusesAnAWSCredentialWithNoSession(t *testing.T) {
	testutil.IsolateConfig(t)
	if err := runAdd(t, "", "ambient", "--aws"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := runCredential(t, "logout", "ambient"); err == nil {
		t.Fatal("logging out a credential that keeps no session succeeded")
	}
}

func TestAWSLoginReceipt(t *testing.T) {
	expires := time.Date(2026, 9, 2, 13, 0, 0, 0, time.UTC)
	receipt := awsLoginReceipt("corp", credstore.SessionInfo{LoggedIn: true, ExpiresAt: expires})

	want := map[string]any{
		"ok": true, "credential": "corp", "storage": "keychain", "expiresAt": shared.FormatExpiry(expires),
	}
	if !maps.Equal(receipt, want) {
		t.Errorf("receipt = %v, want exactly %v", receipt, want)
	}
}
