package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/uigraph-oss/uigraph-cli/pkg/secrets"
)

// Autopilot test secrets. A value is never taken from the command line,
// where it would land in shell history and in ps output: set reads it from
// a hidden prompt, or from stdin when piped. Nothing prints it back.

var (
	secAutopilotURL string
	secOrg          string
	secFrom         string
)

var secretsCmd = &cobra.Command{
	Use:   "secrets",
	Short: "Set the test secrets Autopilot uses to verify a service",
	Long: `Set the test-grade secrets a service's runtime: profile declares. Values are
write-only: once stored they can be replaced or revoked, never read back. An org
admin approves each one before Autopilot uses it, and only verification runs see it.

Needs your own token in UIGRAPH_USER_TOKEN, plus --autopilot-url (UIGRAPH_AUTOPILOT_URL)
and --org (UIGRAPH_ORG_ID).`,
}

var secretsSetCmd = &cobra.Command{
	Use:   "set <service> <NAME>",
	Short: "Store a value (read from a hidden prompt or stdin, never from arguments)",
	Example: `  uigraph secrets set billing STRIPE_TEST_KEY
  pbpaste | uigraph secrets set billing STRIPE_TEST_KEY`,
	Args: exactArgs(2, "set <service> <NAME>; the value is read from a hidden prompt or stdin, never from arguments"),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, err := secretsClient()
		if err != nil {
			return err
		}
		value, err := readSecretValue(cmd.InOrStdin(), cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		v, err := c.Set(cmd.Context(), org, args[0], args[1], value)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "✓ Stored %s for %s as a test-grade secret (version %d). %s\n",
			v.Name, v.Service, v.Version, approvalNote(v))
		return nil
	},
}

var secretsLinkCmd = &cobra.Command{
	Use:   "link <service> <NAME> --from <reference>",
	Short: "Point at a value in an existing secret manager instead of storing it",
	Example: `  uigraph secrets link billing STRIPE_TEST_KEY --from vault://ci/billing/stripe-test-key
  uigraph secrets link billing STRIPE_TEST_KEY --from aws-sm://ci/billing/stripe-test-key`,
	Args: exactArgs(2, "link <service> <NAME> --from <reference>"),
	RunE: func(cmd *cobra.Command, args []string) error {
		if secFrom == "" {
			return errors.New("--from is required, e.g. --from vault://ci/billing/stripe-test-key")
		}
		c, org, err := secretsClient()
		if err != nil {
			return err
		}
		v, err := c.Link(cmd.Context(), org, args[0], args[1], secFrom)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "✓ Linked %s for %s to %s. Autopilot reads it at run time. %s\n",
			v.Name, v.Service, v.Ref, approvalNote(v))
		return nil
	},
}

var secretsListCmd = &cobra.Command{
	Use:   "list [service]",
	Short: "List secrets and their status (never their values)",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, org, err := secretsClient()
		if err != nil {
			return err
		}
		service := ""
		if len(args) == 1 {
			service = args[0]
		}
		items, err := c.List(cmd.Context(), org, service)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if len(items) == 0 {
			_, _ = fmt.Fprintln(out, "No secrets set.")
			return nil
		}
		for _, v := range items {
			status := "waiting for approval"
			switch {
			case v.Revoked:
				status = "revoked"
			case v.Approved:
				status = "approved by " + v.ApprovedBy
			}
			extra := ""
			if v.RotationDue {
				extra = ", rotation due"
			}
			_, _ = fmt.Fprintf(out, "%s/%s\t%s\t%s, set by %s, rotated %s%s\n", v.Service, v.Name, v.Kind, status,
				v.SetBy, v.RotatedAt.Format("2006-01-02"), extra)
		}
		return nil
	},
}

func approvalNote(v *secrets.View) string {
	if v.Approved {
		return "Approved."
	}
	return "Waiting for admin approval."
}

// exactArgs is cobra.ExactArgs with an error that never repeats what was
// typed: a value pasted as an extra argument must not be echoed back.
func exactArgs(n int, usage string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) != n {
			return fmt.Errorf("expected %d arguments: %s", n, usage)
		}
		return nil
	}
}

func secretsClient() (*secrets.Client, string, error) {
	base := firstSet(secAutopilotURL, os.Getenv("UIGRAPH_AUTOPILOT_URL"))
	org := firstSet(secOrg, os.Getenv("UIGRAPH_ORG_ID"))
	token := os.Getenv("UIGRAPH_USER_TOKEN")
	switch {
	case base == "":
		return nil, "", errors.New("set --autopilot-url or UIGRAPH_AUTOPILOT_URL")
	case org == "":
		return nil, "", errors.New("set --org or UIGRAPH_ORG_ID")
	case token == "":
		return nil, "", errors.New("set UIGRAPH_USER_TOKEN to your own UIGraph token")
	}
	return &secrets.Client{BaseURL: base, Token: token}, org, nil
}

func firstSet(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// Swapped in tests.
var (
	stdinIsTerminal = func(in io.Reader) bool {
		f, ok := in.(*os.File)
		return ok && term.IsTerminal(int(f.Fd()))
	}
	readHidden = func(in io.Reader) ([]byte, error) {
		return term.ReadPassword(int(in.(*os.File).Fd()))
	}
)

// readSecretValue reads the value from a hidden prompt on a terminal, or
// from stdin when piped (one trailing newline dropped). It never echoes it.
func readSecretValue(in io.Reader, prompt io.Writer) (string, error) {
	var raw []byte
	if stdinIsTerminal(in) {
		_, _ = fmt.Fprint(prompt, "Paste value (input hidden): ")
		b, err := readHidden(in)
		_, _ = fmt.Fprintln(prompt)
		if err != nil {
			return "", fmt.Errorf("read value: %w", err)
		}
		raw = b
	} else {
		b, err := io.ReadAll(io.LimitReader(bufio.NewReader(in), 64<<10))
		if err != nil {
			return "", fmt.Errorf("read value from stdin: %w", err)
		}
		raw = b
	}
	v := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if v == "" {
		return "", errors.New("no value given: paste it at the prompt or pipe it on stdin")
	}
	return v, nil
}

func init() {
	for _, c := range []*cobra.Command{secretsSetCmd, secretsLinkCmd, secretsListCmd} {
		c.Flags().StringVar(&secAutopilotURL, "autopilot-url", "", "UIGraph URL serving /api/v1/autopilot (default UIGRAPH_AUTOPILOT_URL)")
		c.Flags().StringVar(&secOrg, "org", "", "Org id (default UIGRAPH_ORG_ID)")
		secretsCmd.AddCommand(c)
	}
	secretsLinkCmd.Flags().StringVar(&secFrom, "from", "", "Reference to the value: vault://<mount>/<path>[#field] or aws-sm://<name or ARN>")
	// Registered here rather than in root.go so this command stays in its own file.
	rootCmd.AddCommand(secretsCmd)
}
