package cli

import (
	"github.com/BenjaminBenetti/fleet-man/internal/projectsettings"
	"github.com/spf13/cobra"
)

func newProjectSettingsCmd() *cobra.Command {
	return &cobra.Command{Use: "project-settings", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return projectsettings.Serve(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
}
