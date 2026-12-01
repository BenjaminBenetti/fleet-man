//go:build !nok8s

package cli

import (
	"os"

	"github.com/BenjaminBenetti/fleet-man/internal/gui"
	"github.com/spf13/cobra"
)

func newGUICmd() *cobra.Command {
	var foreground bool
	cmd := &cobra.Command{
		Use:   "gui",
		Short: "Open the desktop GUI",
		Long:  "Open the desktop GUI, or raise it when it is already open.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			return gui.Run(cmd.Context(), gui.Options{Foreground: foreground, Stderr: os.Stderr})
		},
	}
	cmd.Flags().BoolVarP(&foreground, "foreground", "f", false, "stay attached to the terminal")
	cmd.AddCommand(newGUIPluginCmd())
	return cmd
}
