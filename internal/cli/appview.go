package cli

import (
	"os"
	"syscall"

	"github.com/BenjaminBenetti/fleet-man/internal/appview"
	"github.com/BenjaminBenetti/fleet-man/internal/appview/tap"
	"github.com/spf13/cobra"
)

func newAppViewCmd() *cobra.Command {
	view := &cobra.Command{
		Use: "appview", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return appview.RunHelper(cmd.Context(), appPipe(os.Stdin), appPipe(os.Stdout))
		},
	}
	view.AddCommand(&cobra.Command{
		Use: "tap", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return tap.Run(cmd.Context(), appPipe(os.Stdin), appPipe(os.Stdout))
		},
	})
	view.AddCommand(&cobra.Command{
		Use: "connect", Hidden: true, Args: cobra.ExactArgs(1), SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return appview.ConnectPort(cmd.Context(), os.Stdin, args[0])
		},
	})
	view.AddCommand(&cobra.Command{
		Use: "sockets", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return appview.RunSocketReader(appPipe(os.Stdin), appPipe(os.Stdout))
		},
	})
	view.AddCommand(&cobra.Command{
		Use: "guard", Hidden: true, Args: cobra.NoArgs, SilenceUsage: true, SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return appview.GuardCreation(cmd.Context(), appPipe(os.Stdin))
		},
	})
	return view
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
