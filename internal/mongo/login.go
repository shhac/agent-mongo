package mongo

import (
	"context"

	"go.mongodb.org/mongo-driver/v2/bson"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/shhac/agent-mongo/internal/config"
	"github.com/shhac/agent-mongo/internal/credential"
	"github.com/shhac/agent-mongo/internal/mongouri"
)

// humanLogin is the driver-facing half of an interactive login: it converts
// between the driver's OIDC types and agent-mongo's, runs the flow's
// person-facing half, and remembers the session it produced.
//
// A type rather than a closure inside Login so the conversion can be
// exercised directly. Everything fiddly lives here — the server's IdP metadata
// may be absent, and the driver wants pointers for the optional fields — and
// none of it would otherwise run outside a live OIDC-configured deployment.
type humanLogin struct {
	host    string
	run     credential.LoginFunc
	session credential.Session
}

func (d *humanLogin) callback(
	ctx context.Context, args *options.OIDCArgs,
) (*options.OIDCCredential, error) {
	var idp credential.IDPInfo
	if args != nil && args.IDPInfo != nil {
		idp = credential.IDPInfo{
			Issuer:   args.IDPInfo.Issuer,
			ClientID: args.IDPInfo.ClientID,
			Scopes:   args.IDPInfo.RequestScopes,
		}
	}

	session, err := d.run(ctx, idp, d.host)
	if err != nil {
		return nil, err
	}
	d.session = session

	result := &options.OIDCCredential{AccessToken: session.AccessToken}
	if session.RefreshToken != "" {
		refresh := session.RefreshToken
		result.RefreshToken = &refresh
	}
	if !session.ExpiresAt.IsZero() {
		expiry := session.ExpiresAt
		result.ExpiresAt = &expiry
	}
	return result, nil
}

// Login performs an interactive OIDC login against a deployment with the
// given flow and returns the session to store.
//
// It connects rather than talking to the identity provider directly, because
// the deployment is what says which provider guards it: the driver's human flow
// asks the server for its IdP metadata and hands it to the callback. That is
// why the flows store no issuer or client id of their own, and why a login
// needs a connection.
//
// No operation timeout is applied. A person has to read a code or open a link
// and approve, which is not a query; the driver bounds its human callback at
// five minutes.
func Login(
	ctx context.Context, conn config.Connection, appName string, run credential.LoginFunc,
) (credential.Session, error) {
	login := &humanLogin{
		host: mongouri.HostKey(conn.ConnectionString),
		run:  run,
	}

	clientOpts := baseClientOptions(conn.ConnectionString, appName).
		SetAuth(options.Credential{
			AuthMechanism:     oidcMechanism,
			OIDCHumanCallback: login.callback,
		})

	client, err := driver.Connect(clientOpts)
	if err != nil {
		return credential.Session{}, err
	}
	defer disconnect(client)

	// The connection is lazy, so something has to actually run for the driver
	// to authenticate and the callback to fire.
	if err := client.Database("admin").
		RunCommand(ctx, bson.D{{Key: "ping", Value: 1}}).Err(); err != nil {
		return credential.Session{}, err
	}
	if login.session.AccessToken == "" {
		return credential.Session{}, credential.LoginNotAttemptedError()
	}
	return login.session, nil
}
