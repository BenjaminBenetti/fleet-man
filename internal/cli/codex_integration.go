package cli

import (
	"os"
	"path/filepath"

	"github.com/BenjaminBenetti/fleet-man/internal/agentstrategy"
	"github.com/BenjaminBenetti/fleet-man/internal/codexintegration"
	"github.com/BenjaminBenetti/fleet-man/internal/mcpbridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

func newCodexSetupCmd() *cobra.Command {
	var userHooks bool
	cmd := &cobra.Command{
		Use: "codex-setup", Hidden: true, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if userHooks {
				dir := os.Getenv("CODEX_HOME")
				if dir == "" {
					home, err := os.UserHomeDir()
					if err != nil {
						return err
					}
					dir = filepath.Join(home, ".codex")
				}
				return codexintegration.Install(dir, false)
			}
			info, err := os.Stat(filepath.Dir(mcpbridge.ContainerSocketPath))
			return codexintegration.Install("/etc/codex", err == nil && info.IsDir())
		},
	}
	cmd.Flags().BoolVar(&userHooks, "user-hooks", false, "Install reviewable hooks in the user's Codex home")
	return cmd
}

func newCodexHookCmd() *cobra.Command {
	return &cobra.Command{
		Use: "codex-hook", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return codexintegration.Record(cmd.InOrStdin(), "/tmp/fleet-man")
		},
	}
}

func newCodexFooterCmd() *cobra.Command {
	return &cobra.Command{
		Use: "codex-footer", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			path := filepath.Join(filepath.Dir(mcpbridge.ContainerSocketPath), agentstrategy.StatusModFileName)
			return codexintegration.FooterServer(path).Run(cmd.Context(), &mcp.StdioTransport{})
		},
	}
}
