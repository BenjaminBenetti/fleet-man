package cli

import (
	"os"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/spf13/cobra"
)

func newAppViewCmd() *cobra.Command {
	return &cobra.Command{
		Use: "appview", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return appview.RunHelper(cmd.Context(), appPipe(os.Stdin), appPipe(os.Stdout))
		},
	}
}

// Make inherited exec pipes pollable so a lease timeout can interrupt
// either a blocked stdin read or a stdout write to a stalled daemon.
func appPipe(file *os.File) *os.File {
	fd := file.Fd()
	if syscall.SetNonblock(int(fd), true) == nil {
		return os.NewFile(fd, file.Name())
	}
	return file
}
