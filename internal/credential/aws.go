package credential

// The aws kind: what an AWS credential may be configured as, and where it may
// authenticate. How a session is obtained and kept is in awssession.go.

import (
	"regexp"
	"time"

	"github.com/shhac/agent-mongo/internal/config"
)

// awsSourceHandler is what an AWS source supplies. One entry in the awsSources
// table registers a source, the same way the flows table registers an OIDC
// flow.
type awsSourceHandler struct {
	// validate rejects a recipe this build cannot drive.
	validate func(alias string, source *config.AWSSource) error
	// keepsSession marks a source a person logs in to, whose temporary keys
	// agent-mongo stores. A source without one leaves the driver to find the
	// keys itself.
	keepsSession bool
}

var awsSources = map[config.AWSSourceType]awsSourceHandler{
	config.AWSSourceEnvironment: {validate: validateAWSEnvironment},
	config.AWSSourceVault:       {validate: validateAWSVault, keepsSession: true},
}

func awsSourceHandlerFor(sourceType config.AWSSourceType) (awsSourceHandler, bool) {
	h, ok := awsSources[sourceType]
	return h, ok
}

// SupportedAWSSources lists the sources this build implements.
func SupportedAWSSources() []string { return sortedNames(awsSources) }

// awsFields is the one thing an AWS credential may keep in the keychain: the
// session an aws-vault login leaves behind. The environment source leaves it
// empty and the generic storage skips it.
var awsFields = []secretField{sessionField}

// requireAWSSession is the kinds-table hook, called only for an entry
// awsKeepsSession accepted: the session is usable exactly when AWSKeys would
// hand its keys over.
//
// It goes to the session directly rather than through AWSKeys, whose
// wrong-kind error lists the supported kinds — which is the table this hook is
// registered in, and so an initialization cycle.
func requireAWSSession(r Resolution) error {
	_, err := r.awsSession(*r.Credential.AWS)
	return err
}

// validateAWS is the kinds-table hook. It runs on every read as well as every
// write, so a hand-edited entry fails at the point of use.
func validateAWS(alias string, entry config.Credential) error {
	// Temporary AWS keys are general AWS credentials for the role, not
	// something scoped to MongoDB, so they live in the keychain or nowhere. A
	// plaintext one can only have been written by hand.
	if entry.Session != "" && entry.Session != Sentinel {
		return PlaintextAWSSessionError(alias)
	}
	return ValidateAWSSource(alias, entry.AWS)
}

// ValidateAWSSource checks a source recipe is one this build can drive, naming
// the valid values so a caller can correct itself.
func ValidateAWSSource(alias string, source *config.AWSSource) error {
	if source == nil {
		return MissingAWSSourceError(alias)
	}
	h, ok := awsSourceHandlerFor(source.Type)
	if !ok {
		return UnsupportedAWSSourceError(alias, source.Type)
	}
	return h.validate(alias, source)
}

func validateAWSEnvironment(alias string, source *config.AWSSource) error {
	if source.Profile != "" || source.Duration != "" {
		return AWSSourceOptionError(alias,
			"the environment source takes no profile or duration: the driver reads the identity this process already has")
	}
	return nil
}

// awsProfilePattern is what a profile name may look like. It is handed to
// aws-vault as an argument, so it must not be readable as a flag; everything
// else here is what AWS config section names actually contain.
var awsProfilePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+=:/-]*$`)

// The session lengths aws-vault can be asked for. STS itself refuses anything
// under fifteen minutes or over twelve hours.
const (
	minAWSDuration = 15 * time.Minute
	maxAWSDuration = 12 * time.Hour
)

func validateAWSVault(alias string, source *config.AWSSource) error {
	if !awsProfilePattern.MatchString(source.Profile) {
		return InvalidAWSProfileError(alias, source.Profile)
	}
	if source.Duration == "" {
		return nil
	}
	duration, err := time.ParseDuration(source.Duration)
	if err != nil || duration < minAWSDuration || duration > maxAWSDuration {
		return InvalidAWSDurationError(alias, source.Duration)
	}
	return nil
}

// DefaultAWSAllowedHosts is where an AWS credential may authenticate when it
// does not name its own hosts: Atlas, and nothing else.
//
// Narrower than the OIDC default on purpose. MONGODB-AWS hands the server a
// signed STS request that names neither the MongoDB host nor the TLS session,
// so a server that receives one can replay it, live, to a real cluster the same
// identity may log in to. Loopback and MongoDB's development domains have no
// business being on the receiving end of that by default.
var DefaultAWSAllowedHosts = []string{
	"*.mongodb.net",
	"*.mongodbgov.net",
}

// awsAllowedHosts is the allowlist policy for an AWS credential.
//
// Any source may name its own list. For the one that keeps a session that is
// safe because the session records the list it was obtained under
// (AWSSession.matches): widening it afterwards strands the session until a
// person logs in again.
func awsAllowedHosts(source *config.AWSSource) []string {
	if source == nil || len(source.AllowedHosts) == 0 {
		return DefaultAWSAllowedHosts
	}
	return source.AllowedHosts
}

// AWSSource returns the source of an AWS credential, stating the invariant the
// driver mapping would otherwise assume.
func (r Resolution) AWSSource() (config.AWSSource, error) {
	if r.Kind != config.KindAWS {
		return config.AWSSource{}, UnsupportedKindError(r.Alias, r.Kind)
	}
	if r.Credential.AWS == nil {
		return config.AWSSource{}, MissingAWSSourceError(r.Alias)
	}
	return *r.Credential.AWS, nil
}

// awsKeepsSession reports whether an entry is an AWS credential on a source a
// person logs in to.
func awsKeepsSession(entry config.Credential) bool {
	if entry.ResolvedKind() != config.KindAWS || entry.AWS == nil {
		return false
	}
	h, ok := awsSourceHandlerFor(entry.AWS.Type)
	return ok && h.keepsSession
}
