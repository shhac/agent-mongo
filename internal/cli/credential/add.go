package credential

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	out "github.com/shhac/lib-agent-output"

	"github.com/shhac/agent-mongo/internal/config"
	credstore "github.com/shhac/agent-mongo/internal/credential"
)

// addFlags is every flag `credential add` accepts, across all kinds. Which
// subset applies is decided by the kind selector; kindFromFlags enforces that
// the sets are not mixed.
type addFlags struct {
	username string
	password string
	form     bool

	oidc          bool
	environment   string
	tokenResource string
	clientID      string
	tokenFile     string
	device        bool
	browser       bool
	redirectURI   string

	aws      bool
	awsVault string
	duration string

	allowedHosts []string
}

// addKind is one kind's place on the command line: the flag that selects it
// (none for SCRAM, the default), the flags it takes, and what stores it.
//
// --allowed-hosts is listed under both kinds that take one rather than treated
// as common, so it is still refused for SCRAM.
type addKind struct {
	kind     config.Kind
	selector string
	flags    []string
	add      func(cmd *cobra.Command, name string, flags addFlags) error
}

var addKinds = []addKind{
	{
		kind:  config.KindSCRAM,
		flags: []string{"username", "password", "form"},
		add:   addSCRAM,
	},
	{
		kind:     config.KindOIDC,
		selector: "oidc",
		flags: []string{
			"environment", "token-resource", "client-id", "token-file", "device", "browser", "redirect-uri", "allowed-hosts",
		},
		add: addOIDC,
	},
	{
		kind:     config.KindAWS,
		selector: "aws",
		flags:    []string{"aws-vault", "duration", "allowed-hosts"},
		add:      func(_ *cobra.Command, name string, flags addFlags) error { return addAWS(name, flags) },
	},
}

func registerAdd(parent *cobra.Command) {
	var flags addFlags

	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Add or update a stored credential",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, err := kindFromFlags(cmd)
			if err != nil {
				return err
			}
			return kind.add(cmd, args[0], flags)
		},
	}

	cmd.Flags().StringVar(&flags.username, "username", "", "MongoDB username")
	cmd.Flags().StringVar(&flags.password, "password", "", "MongoDB password")
	cmd.Flags().BoolVar(&flags.form, "form", false,
		"Prompt for missing username/password via a native OS dialog (LLM-safe; the secret is typed directly into the OS, never seen by the agent)")

	cmd.Flags().BoolVar(&flags.oidc, "oidc", false,
		"Store an OIDC credential: the identity provider issues short-lived tokens, so no password is stored")
	cmd.Flags().StringVar(&flags.environment, "environment", "",
		"OIDC platform identity to use: k8s, azure, or gcp")
	cmd.Flags().StringVar(&flags.tokenResource, "token-resource", "",
		"OIDC token audience (required for --environment azure and gcp)")
	cmd.Flags().StringVar(&flags.clientID, "client-id", "",
		"OIDC managed-identity client id (azure only)")
	cmd.Flags().BoolVar(&flags.device, "device", false,
		"Log in interactively against the deployment's identity provider (workforce federation)")
	cmd.Flags().BoolVar(&flags.browser, "browser", false,
		"Log in in a browser against the deployment's identity provider (authorization code + PKCE; for IdPs without a device grant, such as JumpCloud)")
	cmd.Flags().StringVar(&flags.redirectURI, "redirect-uri", "",
		"Browser flow: the loopback redirect registered with the IdP (default "+credstore.DefaultBrowserRedirectURI+")")
	cmd.Flags().StringVar(&flags.tokenFile, "token-file", "",
		"Absolute path to a file holding an OIDC token issued by something else")
	cmd.Flags().BoolVar(&flags.aws, "aws", false,
		"Store an AWS IAM credential (MONGODB-AWS). Alone, the driver uses the identity this process already has")
	cmd.Flags().StringVar(&flags.awsVault, "aws-vault", "",
		"AWS: the aws-vault profile to log in through; its temporary credentials are kept in the OS keychain until they expire")
	cmd.Flags().StringVar(&flags.duration, "duration", "",
		"AWS: session length to ask aws-vault for, 15m to 12h (default: aws-vault's own, 1h)")

	cmd.Flags().StringSliceVar(&flags.allowedHosts, "allowed-hosts", nil,
		"Hosts an OIDC or AWS credential may authenticate to (default: MongoDB-owned domains)")

	parent.AddCommand(cmd)
}

// kindFromFlags decides which kind is being added.
//
// Pairwise exclusion rules were the obvious way to express this and got it
// wrong twice: the cross product missed --password against the OIDC flags, and
// an OIDC flag given without --oidc was accepted and then ignored, so
// `credential add x --environment k8s` complained about a missing password.
// Deriving the kind from the selector and then checking every other flag given
// against that kind's own list makes both a named error and keeps a new kind
// to one entry in a table.
func kindFromFlags(cmd *cobra.Command) (addKind, error) {
	chosen, err := selectedKind(cmd)
	if err != nil {
		return addKind{}, err
	}
	if stray := strayFlags(cmd, chosen); len(stray) > 0 {
		return addKind{}, strayFlagError(chosen, stray)
	}
	return chosen, nil
}

// selectedKind is the kind whose selector was given, or SCRAM when none was.
func selectedKind(cmd *cobra.Command) (addKind, error) {
	var selected []addKind
	for _, kind := range addKinds {
		if kind.selector != "" && cmd.Flags().Changed(kind.selector) {
			selected = append(selected, kind)
		}
	}
	switch len(selected) {
	case 0:
		return addKinds[0], nil
	case 1:
		return selected[0], nil
	default:
		return addKind{}, out.New(
			fmt.Sprintf("--%s and --%s select different credential kinds", selected[0].selector, selected[1].selector),
			out.FixableByAgent,
		).WithHint("Pass one of them.")
	}
}

// strayFlags lists the kind-specific flags given that the chosen kind does not
// take. A flag two kinds share is named once.
func strayFlags(cmd *cobra.Command, chosen addKind) []string {
	var stray []string
	for _, kind := range addKinds {
		for _, name := range kind.flags {
			if cmd.Flags().Changed(name) && !slices.Contains(chosen.flags, name) && !slices.Contains(stray, name) {
				stray = append(stray, name)
			}
		}
	}
	return stray
}

// strayFlagError says which flags do not belong and how to make them belong.
// Without a selector the fix is to add one; with one, the flags are the
// mistake.
func strayFlagError(chosen addKind, stray []string) error {
	given := strings.Join(dashed(stray), ", ")
	if chosen.selector != "" {
		return out.New(
			fmt.Sprintf("--%s cannot be combined with %s: an %s credential does not take them",
				chosen.selector, given, kindLabel(chosen)),
			out.FixableByAgent,
		).WithHint("Drop " + given + ", or drop --" + chosen.selector + ".")
	}
	taking := takers(stray)
	return out.New(
		fmt.Sprintf("%s only applies to an %s credential", given, joinKinds(taking, kindLabel)),
		out.FixableByAgent,
	).WithHint("Add " + joinKinds(taking, selectorFlag) + ", or drop " + given + ".")
}

// takers is the selectable kinds that accept every one of these flags, or all
// of the selectable kinds when the flags belong to more than one.
func takers(flags []string) []addKind {
	var selectable, taking []addKind
	for _, kind := range addKinds {
		if kind.selector == "" {
			continue
		}
		selectable = append(selectable, kind)
		if !slices.ContainsFunc(flags, func(name string) bool { return !slices.Contains(kind.flags, name) }) {
			taking = append(taking, kind)
		}
	}
	if len(taking) == 0 {
		return selectable
	}
	return taking
}

func kindLabel(kind addKind) string    { return strings.ToUpper(string(kind.kind)) }
func selectorFlag(kind addKind) string { return "--" + kind.selector }

func joinKinds(kinds []addKind, render func(addKind) string) string {
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, render(kind))
	}
	return strings.Join(names, " or ")
}

func dashed(names []string) []string {
	flags := make([]string, 0, len(names))
	for _, name := range names {
		flags = append(flags, "--"+name)
	}
	return flags
}
