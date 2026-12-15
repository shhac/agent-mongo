package credential

import (
	"errors"
	"testing"

	"github.com/shhac/agent-mongo/internal/config"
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
		{"the shortest duration", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "15m"}, false},
		{"the longest duration", &config.AWSSource{Type: config.AWSSourceVault, Profile: "prod", Duration: "12h"}, false},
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
