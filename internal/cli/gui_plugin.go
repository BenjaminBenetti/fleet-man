//go:build !nok8s

package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/BenjaminBenetti/fleet-man/internal/gui"
	"github.com/BenjaminBenetti/fleet-man/internal/gui/plugins"
	"github.com/spf13/cobra"
)

// loadTimeout bounds waiting for a running GUI to load what was built.
const loadTimeout = 6 * time.Second

func newGUIPluginCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plugin",
		Short: "Manage panes of your own in the GUI",
		Long: "Manage GUI plugins: panes of your own, each a folder of ~/.fleet/plugins.\n" +
			"A running GUI builds and loads them as they are saved.",
	}
	cmd.AddCommand(newGUIPluginListCmd(), newGUIPluginNewCmd(), newGUIPluginCheckCmd(), newGUIPluginOpenCmd(), newGUIPluginShotCmd())
	return cmd
}

func newGUIPluginListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List plugins and their panes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cmd.SilenceUsage = true
			all, err := plugins.Scan()
			if err != nil {
				return err
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "PLUGIN\tVERSION\tPANES\tNAME")
			for _, p := range all {
				var panes []string
				for _, x := range p.Panes {
					panes = append(panes, x.ID)
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.ID, p.Version, strings.Join(panes, ","), p.Name)
			}
			return w.Flush()
		},
	}
}

func newGUIPluginNewCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "new <plugin>",
		Short: "Write a small plugin to start from",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			if err := gui.InstallPluginSDK(); err != nil {
				return err
			}
			p, err := plugins.New(args[0], name)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), p.Dir)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "what it is called")
	return cmd
}

func newGUIPluginCheckCmd() *cobra.Command {
	var types bool
	cmd := &cobra.Command{
		Use:   "check [plugin...]",
		Short: "Build plugins and report what is wrong with them",
		Long: "Build plugins, all of them unless named, and report what is wrong with them.\n" +
			"With the GUI running, also whether it loaded them and what they threw.",
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			if err := gui.InstallPluginSDK(); err != nil {
				return err
			}
			exports, err := plugins.LoadExports()
			if err != nil {
				return err
			}
			var list []plugins.Plugin
			for _, id := range args {
				p, err := plugins.Find(strings.TrimSuffix(id, string(filepath.Separator)))
				if err != nil {
					return err
				}
				list = append(list, p)
			}
			if len(args) == 0 {
				if list, err = plugins.Scan(); err != nil {
					return err
				}
			}
			failed := false
			for _, p := range list {
				if types {
					ok, err := plugins.CheckTypes(cmd.Context(), p, cmd.OutOrStdout())
					if err != nil {
						return err
					}
					failed = failed || !ok
				}
				if !checkPlugin(cmd.OutOrStdout(), p, exports, gui.Running()) {
					failed = true
				}
			}
			if failed {
				cmd.SilenceErrors = true
				return errors.New("a plugin has problems")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&types, "types", false, "check its types, too (installs the compiler with npm the first time)")
	return cmd
}

// checkPlugin reports on one plugin; false is that something is wrong.
func checkPlugin(w io.Writer, p plugins.Plugin, exports plugins.Exports, running bool) bool {
	b := plugins.Build(p, exports)
	for _, x := range b.Warnings {
		fmt.Fprintf(w, "%s: warning: %s\n", p.ID, x)
	}
	if len(b.Errors) > 0 {
		for _, x := range b.Errors {
			fmt.Fprintf(w, "%s: error: %s\n", p.ID, x)
		}
		return false
	}
	fmt.Fprintf(w, "%s: builds (%d KB)\n", p.ID, (len(b.Code)+1023)/1024)
	if !running {
		fmt.Fprintf(w, "%s: the GUI is not running, so it was not loaded\n", p.ID)
		return true
	}
	var st plugins.Status
	for end := time.Now().Add(loadTimeout); ; time.Sleep(100 * time.Millisecond) {
		var err error
		st, err = plugins.ReadStatus(p.ID)
		if err == nil && st.Window != nil && st.Window.Hash == b.Hash {
			break
		}
		if time.Now().After(end) {
			fmt.Fprintf(w, "%s: error: the GUI has not loaded it\n", p.ID)
			return false
		}
	}
	// What breaks at its first render does so right after loading.
	if since := time.Since(st.Window.At); since < time.Second {
		time.Sleep(time.Second - since)
		st, _ = plugins.ReadStatus(p.ID)
	}
	if st.Window == nil {
		return false
	}
	switch st.Window.State {
	case "off":
		fmt.Fprintf(w, "%s: turned off in the GUI\n", p.ID)
	case "failed":
		fmt.Fprintf(w, "%s: error: it does not load: %s\n%s\n", p.ID, st.Window.Message, indent(st.Window.Stack))
		return false
	default:
		fmt.Fprintf(w, "%s: loaded\n", p.ID)
	}
	for _, e := range st.Runtime {
		where := ""
		if e.Pane != "" {
			where = " in pane " + e.Pane
		}
		fmt.Fprintf(w, "%s: error%s at %s: %s\n%s\n", p.ID, where, e.At.Local().Format(time.TimeOnly), e.Message, indent(e.Stack))
	}
	return len(st.Runtime) == 0
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n    ")
}

// paneParams names a pane for the window.
type paneParams struct {
	Plugin   string `json:"plugin"`
	Pane     string `json:"pane"`
	Fleet    string `json:"fleet,omitempty"`
	Instance string `json:"instance,omitempty"`
}

func paneFlags(cmd *cobra.Command, p *paneParams) {
	cmd.Flags().StringVar(&p.Fleet, "fleet", "", "the fleet, for a pane of one")
	cmd.Flags().StringVar(&p.Instance, "instance", "", "the instance, for a pane of one")
}

func (p *paneParams) take(args []string) {
	p.Plugin = args[0]
	if len(args) > 1 {
		p.Pane = args[1]
	}
}

func newGUIPluginOpenCmd() *cobra.Command {
	var p paneParams
	cmd := &cobra.Command{
		Use:   "open <plugin> [pane]",
		Short: "Open a pane in the running GUI",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			p.take(args)
			return gui.Ask(cmd.Context(), "plugin.open", p, nil)
		},
	}
	paneFlags(cmd, &p)
	return cmd
}

func newGUIPluginShotCmd() *cobra.Command {
	var p struct {
		paneParams
		Theme  string `json:"theme,omitempty"`
		Width  int    `json:"width,omitempty"`
		Height int    `json:"height,omitempty"`
	}
	var out string
	cmd := &cobra.Command{
		Use:   "shot <plugin> [pane]",
		Short: "Open a pane in the running GUI and take a picture of it",
		Long:  "Open a pane in the running GUI, take a picture of it and print the PNG's path.",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			p.take(args)
			var shot struct {
				Path string `json:"path"`
			}
			if err := gui.Ask(cmd.Context(), "plugin.shot", p, &shot); err != nil {
				return err
			}
			if out != "" {
				body, err := os.ReadFile(shot.Path)
				if err != nil {
					return err
				}
				if err := os.WriteFile(out, body, 0o600); err != nil {
					return err
				}
				shot.Path = out
			}
			fmt.Fprintln(cmd.OutOrStdout(), shot.Path)
			return nil
		},
	}
	paneFlags(cmd, &p.paneParams)
	cmd.Flags().StringVar(&p.Theme, "theme", "", `show it in "light", "dark" or the theme of that id`)
	cmd.Flags().IntVar(&p.Width, "width", 0, "show it that wide, at most as its panel")
	cmd.Flags().IntVar(&p.Height, "height", 0, "show it that high, at most as its panel")
	cmd.Flags().StringVarP(&out, "output", "o", "", "where to write the PNG")
	return cmd
}
