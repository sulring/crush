package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/crush/internal/config"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"github.com/tidwall/gjson"
)

var secretsCmd = &cobra.Command{
	Use:   "secrets",
	Short: "Manage provider API keys and tokens",
	Long: `Manage the credentials file that holds provider API keys and OAuth tokens.

Crush keeps credentials out of its config files so that an agent reading or
editing the config (for example to add a model) never sees them. Keys entered
in the TUI and tokens from "crush login" are stored here automatically; keys
found in the data config by older versions are moved here on startup.

Values are never printed.`,
	Example: `
# Store an API key (prompts without echo)
crush secrets set openrouter

# Store an API key from a password manager
pass show openrouter | crush secrets set openrouter

# List what is stored
crush secrets list

# Remove a provider's credentials
crush secrets rm openrouter
`,
}

var secretsSetCmd = &cobra.Command{
	Use:   "set <provider>",
	Short: "Store a provider API key",
	Long: `Store a provider API key in the credentials file.

The key is read from the terminal without echo, or from stdin when it is not
a terminal. It is never accepted as an argument, so it stays out of the shell
history and the process list.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		key, err := readSecret(cmd, fmt.Sprintf("API key for %s: ", args[0]))
		if err != nil {
			return err
		}
		if key == "" {
			return fmt.Errorf("empty API key")
		}
		path := "providers." + gjson.Escape(args[0]) + ".api_key"
		if err := config.SetSecret(cmd.Context(), path, key); err != nil {
			return err
		}
		cmd.Printf("Stored API key for %s in %s\n", args[0], config.GlobalSecrets())
		return nil
	},
}

var secretsListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "List stored credentials without their values",
	Args:    cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		entries, err := config.ListSecrets()
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			cmd.Println("No credentials stored in", config.GlobalSecrets())
			return nil
		}
		for _, e := range entries {
			kind := e.Field
			switch e.Field {
			case "api_key":
				kind = "api key"
			case "oauth", "oauth_token":
				kind = "oauth token"
			}
			section := "provider"
			if e.Section == "mcp" {
				section = "mcp"
			}
			cmd.Printf("%-8s  %-24s  %s\n", section, e.Name, kind)
		}
		return nil
	},
}

var secretsRmCmd = &cobra.Command{
	Use:     "rm <provider>",
	Aliases: []string{"remove"},
	Short:   "Remove a provider's stored credentials",
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		section := "providers"
		fields := []string{"api_key", "oauth"}
		if mcp, _ := cmd.Flags().GetBool("mcp"); mcp {
			section = "mcp"
			fields = []string{"oauth_token"}
		}
		base := section + "." + gjson.Escape(args[0]) + "."
		keys := make([]string, len(fields))
		for i, f := range fields {
			keys[i] = base + f
		}
		if err := config.RemoveSecrets(cmd.Context(), keys...); err != nil {
			return err
		}
		cmd.Printf("Removed credentials for %s\n", args[0])
		return nil
	},
}

var secretsPathCmd = &cobra.Command{
	Use:   "path",
	Short: "Print the credentials file path",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		cmd.Println(config.GlobalSecrets())
	},
}

func init() {
	secretsRmCmd.Flags().Bool("mcp", false, "Remove an MCP server's OAuth token instead")
	secretsCmd.AddCommand(secretsSetCmd, secretsListCmd, secretsRmCmd, secretsPathCmd)
}

// readSecret reads a secret from the terminal without echo, or the first
// line of stdin when stdin is not a terminal.
func readSecret(cmd *cobra.Command, prompt string) (string, error) {
	in := cmd.InOrStdin()
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		fmt.Fprint(cmd.ErrOrStderr(), prompt)
		b, err := term.ReadPassword(f.Fd())
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
