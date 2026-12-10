package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/BenjaminBenetti/fleet-man/fleetgrpc"
	"github.com/BenjaminBenetti/fleet-man/internal/fleet"
	"github.com/BenjaminBenetti/fleet-man/internal/fleetclient"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

func newWorkflowCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "workflow", Short: "Build workflows and inspect their runs"}
	cmd.AddCommand(&cobra.Command{Use: "apply <fleet> <definition.yaml>", Short: "Create or update a workflow from YAML", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		w, err := fleet.ParseWorkflow(b)
		if err != nil {
			return err
		}
		_, err = mutateAutomation(cmd.Context(), args[0], func(s fleet.FleetSettings) (fleet.FleetSettings, error) { return fleet.UpsertWorkflow(s, w) })
		if err == nil {
			fmt.Fprintln(cmd.OutOrStdout(), w.Name)
		}
		return err
	}})
	cmd.AddCommand(newWorkflowExportCmd(), newWorkflowImportCmd())
	cmd.AddCommand(&cobra.Command{Use: "list <fleet>", Short: "List workflow definitions", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		s, err := loadAutomation(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		for _, w := range s.Workflows {
			fmt.Fprintln(cmd.OutOrStdout(), w.Name)
		}
		return nil
	}})
	cmd.AddCommand(&cobra.Command{Use: "show <fleet> <workflow>", Short: "Print the saved YAML definition", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		s, err := loadAutomation(cmd.Context(), args[0])
		if err != nil {
			return err
		}
		w, ok := fleet.FindWorkflow(s.Workflows, args[1])
		if !ok {
			return fmt.Errorf("workflow %q not found", args[1])
		}
		return yaml.NewEncoder(cmd.OutOrStdout()).Encode(w)
	}})
	cmd.AddCommand(&cobra.Command{Use: "delete <fleet> <workflow>", Short: "Delete a workflow definition", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		_, err := mutateAutomation(cmd.Context(), args[0], func(s fleet.FleetSettings) (fleet.FleetSettings, error) { return fleet.DeleteWorkflow(s, args[1]) })
		return err
	}})
	var file string
	run := &cobra.Command{Use: "run <fleet> <workflow>", Short: "Start a run and print its ID", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		b := []byte("{}")
		var err error
		if file != "" {
			b, err = os.ReadFile(file)
			if err != nil {
				return err
			}
		}
		conn, err := fleetclient.Dial(cmd.Context())
		if err != nil {
			return err
		}
		defer conn.Close()
		res, err := conn.Service().StartWorkflow(cmd.Context(), &fleetgrpc.StartWorkflowRequest{Fleet: args[0], Workflow: args[1], InputJson: b})
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), res.GetRunId())
		return nil
	}}
	run.Flags().StringVar(&file, "input", "", "JSON file containing the trigger payload")
	cmd.AddCommand(&cobra.Command{Use: "stop <fleet> <run-id>", Short: "Stop a run: cancel its stages and destroy its instances", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		conn, err := fleetclient.Dial(cmd.Context())
		if err != nil {
			return err
		}
		defer conn.Close()
		res, err := conn.Service().StopWorkflowRun(cmd.Context(), &fleetgrpc.StopWorkflowRunRequest{Fleet: args[0], RunId: args[1]})
		if err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), res.GetStatus())
		return nil
	}})
	cmd.AddCommand(run, &cobra.Command{Use: "inspect <fleet> <run-id>", Short: "Show visit inputs, decisions, results, and pending prerequisites", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		conn, err := fleetclient.Dial(cmd.Context())
		if err != nil {
			return err
		}
		defer conn.Close()
		res, err := fleetclient.ReadWorkflowRun(cmd.Context(), conn.Service(), &fleetgrpc.GetWorkflowRunRequest{Fleet: args[0], RunId: args[1]})
		if err != nil {
			return err
		}
		var b bytes.Buffer
		if err := json.Indent(&b, res, "", "  "); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), b.String())
		return nil
	}}, &cobra.Command{Use: "history <fleet> [workflow]", Short: "List workflow runs, newest first", Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
		conn, err := fleetclient.Dial(cmd.Context())
		if err != nil {
			return err
		}
		defer conn.Close()
		req := &fleetgrpc.ListWorkflowRunsRequest{Fleet: args[0]}
		if len(args) == 2 {
			req.Workflow = args[1]
		}
		res, err := conn.Service().ListWorkflowRuns(cmd.Context(), req)
		if err != nil {
			return err
		}
		t := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		fmt.Fprintln(t, "RUN ID\tWORKFLOW\tSTATUS\tSTARTED")
		for _, r := range res.GetRuns() {
			status := r.Status
			if status == "running" && r.GetWaiting() != "" {
				status = "waiting for memory"
			}
			fmt.Fprintf(t, "%s\t%s\t%s\t%s\n", r.RunId, r.Workflow, status, r.Started)
		}
		return t.Flush()
	}})
	return cmd
}
