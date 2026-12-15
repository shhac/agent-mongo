package mongo

// The driver side of MONGODB-AWS: how an AWS credential becomes driver auth
// options.

import (
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/shhac/agent-mongo/internal/credential"
)

// The driver's MONGODB-AWS vocabulary, spelled out for the same reason as the
// OIDC one: the constants are not part of its supported surface.
const (
	awsMechanism        = "MONGODB-AWS"
	awsAuthSource       = "$external"
	awsSessionTokenProp = "AWS_SESSION_TOKEN"
)

// awsCredential replaces the whole Credential, as the OIDC mapping does: the
// credential is the source of truth, and the connection string needs no auth
// parameters of its own.
//
// Stored keys are handed over as the static username, password and session
// token rather than through AWSCredentialsProvider. The driver puts a custom
// provider in a chain ahead of its environment, ECS and EC2 lookups and moves
// on when one fails, so a provider is a way to authenticate as whatever
// identity the host happens to have. Static keys are the first link and, once
// present, the only one consulted; anything that could go wrong fetching them
// has already gone wrong in res.AWSKeys, before a connection exists.
//
// The environment source sets neither, which is exactly the driver's own chain.
func awsCredential(res credential.Resolution) (options.Credential, error) {
	keys, stored, err := res.AWSKeys()
	if err != nil {
		return options.Credential{}, err
	}
	cred := options.Credential{AuthMechanism: awsMechanism, AuthSource: awsAuthSource}
	if !stored {
		return cred, nil
	}
	cred.Username = keys.AccessKeyID
	cred.Password = keys.SecretAccessKey
	cred.PasswordSet = true
	cred.AuthMechanismProperties = map[string]string{awsSessionTokenProp: keys.SessionToken}
	return cred, nil
}
