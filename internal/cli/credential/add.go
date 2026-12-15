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
// (none for SCRAM, the default) and the flags it takes.
//
// --allowed-hosts is listed under both kinds that take one rather than treated
// as common, so it is still refused for SCRAM.
type addKind struct {
	kind     config.Kind
	selector string
	flags    []string
}

var addKinds = []addKind{
	{
		kind:  config.KindSCRAM,
		flags: []string{"username", "password", "form"},
	},
	{
		kind:     config.KindOIDC,
		selector: "oidc",
		flags: []string{
			"environment", "token-resource", "client-id", "token-file", "device", "browser", "redirect-uri", "allowed-hosts",
		},
	},
	{
		kind:     config.KindAWS,
		selector: "aws",
		flags:    []string{"aws-vault", "duration", "allowed-hosts"},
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
			switch kind {
			case config.KindOIDC:
				return addOIDC(cmd, args[0], flags)
			case config.KindAWS:
				return addAWS(args[0], flags)
			default:
				return addSCRAM(cmd, args[0], flags)
			}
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
func kindFromFlags(cmd *cobra.Command) (config.Kind, error) {
	chosen, err := selectedKind(cmd)
	if err != nil {
		return "", err
	}
	if stray := strayFlags(cmd, chosen); len(stray) > 0 {
		return "", strayFlagError(chosen, stray)
	}
	return chosen.kind, nil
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
// take.
func strayFlags(cmd *cobra.Command, chosen addKind) []string {
	var stray []string
	for _, kind := range addKinds {
		for _, name := range changedFlags(cmd, kind.flags) {
			flag := strings.TrimPrefix(name, "--")
			if !slices.Contains(chosen.flags, flag) && !slices.Contains(stray, name) {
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
	given := strings.Join(stray, ", ")
	if chosen.selector != "" {
		return out.New(
			fmt.Sprintf("--%s cannot be combined with %s: %s credential does not take them",
				chosen.selector, given, article(chosen.kind)),
			out.FixableByAgent,
		).WithHint("Drop " + given + ", or drop --" + chosen.selector + ".")
	}
	return out.New(
		fmt.Sprintf("%s only applies to %s credential", given, kindsTaking(stray)),
		out.FixableByAgent,
	).WithHint("Add " + selectorsTaking(stray) + ", or drop " + given + ".")
}

// takers is the kinds, other than SCRAM, that accept every one of these flags.
func takers(flags []string) []addKind {
	var taking []addKind
	for _, kind := range addKinds {
		if kind.selector == "" {
			continue
		}
		accepts := true
		for _, name := range flags {
			accepts = accepts && slices.Contains(kind.flags, strings.TrimPrefix(name, "--"))
		}
		if accepts {
			taking = append(taking, kind)
		}
	}
	return taking
}

func article(kind config.Kind) string { return "an " + strings.ToUpper(string(kind)) }

func kindsTaking(flags []string) string {
	names := []string{}
	for _, kind := range takers(flags) {
		names = append(names, strings.ToUpper(string(kind.kind)))
	}
	if len(names) == 0 {
		return "another kind of"
	}
	return "an " + strings.Join(names, " or ")
}

func selectorsTaking(flags []string) string {
	names := []string{}
	for _, kind := range takers(flags) {
		names = append(names, "--"+kind.selector)
	}
	if len(names) == 0 {
		return "the selector for the kind you mean (--oidc or --aws)"
	}
	return strings.Join(names, " or ")
}

func changedFlags(cmd *cobra.Command, names []string) []string {
	var given []string
	for _, name := range names {
		if cmd.Flags().Changed(name) {
			given = append(given, "--"+name)
		}
	}
	return given
}
