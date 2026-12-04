package cli

import (
	"github.com/BenjaminBenetti/fleet-man/internal/claudequestion"
	"github.com/spf13/cobra"
)

func newClaudeQuestionHookCmd() *cobra.Command {
	return &cobra.Command{
		Use: "claude-question-hook EVENT", Hidden: true, Args: cobra.ExactArgs(1),
		Run: func(cmd *cobra.Command, args []string) {
			claudequestion.Record(args[0], cmd.InOrStdin())
		},
	}
}
