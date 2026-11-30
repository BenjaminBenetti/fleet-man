//go:build nok8s

package cli

import (
	"errors"

	"github.com/spf13/cobra"
)

// newGUICmd is a stub: the pod build runs where there is no display.
func newGUICmd() *cobra.Command {
	return &cobra.Command{
		Use:    "gui",
		Short:  "Open the desktop GUI",
		Hidden: true,
		RunE: func(*cobra.Command, []string) error {
			return errors.New("this fleet build has no GUI")
		},
	}
}
