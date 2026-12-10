package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/spf13/cobra"
)

func newWorkflowExportCmd() *cobra.Command {
	var out string
	cmd := &cobra.Command{
		Use:   "export <fleet> <workflow>",
		Short: "Write a workflow with its agents and triggers",
		Long:  "Write a workflow, the agents its stages run and the triggers that start it,\nas YAML for fleet workflow import.",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			s, err := loadAutomation(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			x, err := fleet.ExportWorkflow(s, args[1])
			if err != nil {
				return err
			}
			data, err := x.YAML()
			if err != nil {
				return err
			}
			if out == "" || out == "-" {
				_, err = cmd.OutOrStdout().Write(data)
				return err
			}
			return os.WriteFile(out, data, 0o644)
		},
	}
	cmd.Flags().StringVarP(&out, "output", "o", "", "write to `file` instead of stdout")
	return cmd
}

func newWorkflowImportCmd() *cobra.Command {
	var (
		name                    string
		replace, dryRun         bool
		use, addAgent           []string
		addTrigger, pause, skip []string
	)
	cmd := &cobra.Command{
		Use:   "import <fleet> <file>",
		Short: "Import a workflow with its agents and triggers",
		Long: `Import a workflow export, or a workflow's YAML (- reads stdin).

An agent the fleet has, by name or definition, runs the stages instead of a
copy. A trigger the fleet has, or one whose name is taken, is skipped. Bash
triggers are added paused. The flags choose otherwise; names are the file's.`,
		Example: "  fleet workflow import prod triage.fleet-workflow.yaml --dry-run\n" +
			"  fleet workflow import prod triage.fleet-workflow.yaml --use reader=my-reader --skip-trigger nightly",
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true // its errors say what is wrong
			data, err := readWorkflowFile(cmd.InOrStdin(), args[1])
			if err != nil {
				return err
			}
			x, err := fleet.ParseWorkflowExport(data)
			if err != nil {
				return err
			}
			c := fleet.WorkflowImport{Name: name, Replace: replace, Agents: map[string]fleet.AgentChoice{}, Triggers: map[string]fleet.TriggerChoice{}}
			agent := func(flag, v string, choose func(name, to string) fleet.AgentChoice) error {
				k, to, _ := strings.Cut(v, "=")
				if _, dup := c.Agents[k]; dup {
					return fmt.Errorf("agent %q is chosen twice", k)
				}
				if k == "" || flag == "use" && to == "" {
					return fmt.Errorf("--%s %q: want agent=name", flag, v)
				}
				c.Agents[k] = choose(k, to)
				return nil
			}
			trigger := func(v string, ch fleet.TriggerChoice) error {
				k, to, _ := strings.Cut(v, "=")
				if k == "" {
					return fmt.Errorf("%q names no trigger", v)
				}
				if _, dup := c.Triggers[k]; dup {
					return fmt.Errorf("trigger %q is chosen twice", k)
				}
				ch.Name = to
				c.Triggers[k] = ch
				return nil
			}
			for _, v := range use {
				if err := agent("use", v, func(_, to string) fleet.AgentChoice { return fleet.AgentChoice{Use: to} }); err != nil {
					return err
				}
			}
			for _, v := range addAgent {
				err := agent("add-agent", v, func(k, to string) fleet.AgentChoice {
					if to == "" {
						to = k
					}
					return fleet.AgentChoice{Create: to}
				})
				if err != nil {
					return err
				}
			}
			for _, set := range []struct {
				values []string
				choice fleet.TriggerChoice
			}{{addTrigger, fleet.TriggerChoice{Add: true}}, {pause, fleet.TriggerChoice{Add: true, Paused: true}}, {skip, fleet.TriggerChoice{}}} {
				for _, v := range set.values {
					if err := trigger(v, set.choice); err != nil {
						return err
					}
				}
			}

			if dryRun {
				s, err := loadAutomation(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				_, res, err := fleet.ImportWorkflow(s, x, c)
				if err != nil {
					return err
				}
				printLines(cmd.OutOrStdout(), res.Lines())
				fmt.Fprintln(cmd.OutOrStdout(), "dry run: nothing changed")
				return nil
			}
			var res fleet.WorkflowImportResult
			warnings, err := mutateAutomation(cmd.Context(), args[0], func(s fleet.FleetSettings) (fleet.FleetSettings, error) {
				next, r, err := fleet.ImportWorkflow(s, x, c)
				res = r
				return next, err
			})
			if err != nil {
				return err
			}
			printLines(cmd.OutOrStdout(), res.Lines())
			printWarnings(cmd.ErrOrStderr(), warnings)
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "name", "", "import the workflow as `name`")
	f.BoolVar(&replace, "replace", false, "replace a stored workflow of that name")
	f.StringArrayVar(&use, "use", nil, "use your agent instead of the file's: `agent=mine`")
	f.StringArrayVar(&addAgent, "add-agent", nil, "add the file's `agent[=name]`")
	f.StringArrayVar(&addTrigger, "add-trigger", nil, "add `trigger[=name]`")
	f.StringArrayVar(&pause, "pause-trigger", nil, "add `trigger[=name]`, paused")
	f.StringArrayVar(&skip, "skip-trigger", nil, "don't add `trigger`")
	f.BoolVarP(&dryRun, "dry-run", "n", false, "print what it would do; change nothing")
	return cmd
}

// readWorkflowFile reads a workflow file, or stdin for -, no larger than an
// export may be.
func readWorkflowFile(stdin io.Reader, path string) ([]byte, error) {
	r := stdin
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(io.LimitReader(r, fleet.MaxWorkflowExportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > fleet.MaxWorkflowExportBytes {
		return nil, fmt.Errorf("%s is larger than a workflow export may be (%d MiB)", path, fleet.MaxWorkflowExportBytes>>20)
	}
	return data, nil
}

func printLines(w io.Writer, lines []string) {
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
}
