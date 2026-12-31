//go:build !nok8s

package cli

import (
	"os"

	"github.com/BenjaminBenetti/fleet-man/internal/gui"
	"github.com/spf13/cobra"
)

func newGUICmd() *cobra.Command {
	var foreground bool
	var desktop string
	cmd := &cobra.Command{
		Use:   "gui",
		Short: "Open the desktop GUI",
		Long:  "Open the desktop GUI, or raise it when it is already open.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			return gui.Run(cmd.Context(), gui.Options{Foreground: foreground, Desktop: desktop, Stderr: os.Stderr})
		},
	}
	cmd.Flags().BoolVarP(&foreground, "foreground", "f", false, "stay attached to the terminal")
	cmd.Flags().StringVar(&desktop, "desktop", "", "open an existing graphical session (fleet/instance/session-id)")
	cmd.AddCommand(newGUIPluginCmd())
	return cmd
}
