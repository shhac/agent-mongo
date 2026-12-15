// Package errors classifies MongoDB failures into the family error contract
// ({error, fixable_by, hint}) and enhances timeout errors with actionable
// hints (raise the timeout, check indexes).
package errors

import (
	stderrors "errors"
	"fmt"
	"strings"

	out "github.com/shhac/lib-agent-output"
	driver "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"
)

// Context carries the query context used to build hints.
type Context struct {
	Database   string
	Collection string
	TimeoutMS  int
	// Connecting marks an error from establishing the connection, before any
	// query ran: running out of time there is not a slow query.
	Connecting bool
}

// isTimeout covers both sides: the server's MaxTimeMSExpired (code 50) and the
// client's own deadline.
func isTimeout(err error) bool { return driver.IsTimeout(err) }

func isAuthError(err error) bool {
	var srvErr driver.ServerError
	if stderrors.As(err, &srvErr) && srvErr.HasErrorCode(18) { // AuthenticationFailed
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "authentication failed") || strings.Contains(msg, "auth error")
}

// authHint says what to check after a refused login.
//
// MONGODB-AWS gets its own two answers because neither is about a password. The
// driver names the mechanism in the error, and reports a host with no AWS
// identity at all as an authentication failure like any other.
func authHint(err error) string {
	msg := err.Error()
	switch {
	case !strings.Contains(msg, "MONGODB-AWS"):
		return "Authentication failed. Check the connection's credential: agent-mongo credential list"
	case strings.Contains(msg, "NoCredentialProviders"):
		return "No AWS identity was found in this environment. Run on a host that has one, wrap the command (aws-vault exec <profile> -- agent-mongo ...), or use a credential added with --aws --aws-vault <profile>."
	default:
		return "The deployment did not accept this AWS identity. Compare the role or user ARN registered as its database user with: aws sts get-caller-identity (an assumed role is registered as arn:aws:iam::<account>:role/<name>)."
	}
}

// isSelectionError reports that no server could be reached. Asked before
// isTimeout: a selection failure wraps the context's deadline error, so the
// driver's IsTimeout reports it as a timeout too, and an unreachable host would
// otherwise be sent off to check its indexes.
func isSelectionError(err error) bool {
	var selErr topology.ServerSelectionError
	return stderrors.As(err, &selErr) || strings.Contains(err.Error(), "server selection error")
}

func unreachable(err error) error {
	return out.Wrap(err, out.FixableByRetry).WithHint(
		"Could not reach the MongoDB server. Check the connection string and network, then retry: agent-mongo connection test")
}

// Enhance wraps a mongo operation error with a fixable_by classification and
// hints. Errors already carrying the contract pass through unchanged.
func Enhance(err error, ectx Context) error {
	if err == nil {
		return nil
	}
	var already *out.Error
	if out.As(err, &already) {
		return err
	}

	switch {
	case isAuthError(err):
		return out.Wrap(err, out.FixableByHuman).WithHint(authHint(err))
	case isSelectionError(err):
		return unreachable(err)
	case ectx.Connecting && isTimeout(err):
		return out.Wrap(err, out.FixableByRetry).WithHints(
			fmt.Sprintf("Could not connect within %dms", ectx.TimeoutMS),
			"Check the network, or allow longer with --timeout <ms>, then retry: agent-mongo connection test")
	case isTimeout(err):
		hints := []string{
			fmt.Sprintf("Query timed out after %dms", ectx.TimeoutMS),
			"Increase with: --timeout <ms> or agent-mongo config set query.timeout <ms>",
		}
		if ectx.Database != "" && ectx.Collection != "" {
			hints = append(hints, fmt.Sprintf(
				"Check indexes: agent-mongo collection indexes %s %s", ectx.Database, ectx.Collection))
		}
		return out.Wrap(err, out.FixableByAgent).WithHints(hints...)
	default:
		return out.Wrap(err, out.FixableByAgent)
	}
}
