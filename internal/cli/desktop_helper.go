package cli

import (
	"os"

	"github.com/BenjaminBenetti/fleet-man/internal/desktop"
	"github.com/spf13/cobra"
)

// The staged fleet binary runs this inside the instance. Names are positional
// arguments, including those starting with a dash. Attach needs a byte-clean
// stdout, so even an invalid request must not print usage there.
func newDesktopHelperCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "desktop-helper",
		Short:              "Manage graphical sessions in an instance (internal)",
		Hidden:             true,
		DisableFlagParsing: true,
		SilenceUsage:       true,
		SilenceErrors:      true,
		Run: func(cmd *cobra.Command, args []string) {
			if code := desktop.RunHelper(cmd.Context(), args, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()); code != 0 {
				os.Exit(code)
			}
		},
	}
}
