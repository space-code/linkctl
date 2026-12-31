package devices

import (
	"encoding/json"
	"fmt"

	"github.com/space-code/linkctl/internal/reporter"
	"github.com/space-code/linkctl/internal/simulator"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/spf13/cobra"
)

type options struct {
	asJSON bool
}

func NewCmdDevices(f *cmdutil.Factory) *cobra.Command {
	return newCmdDevices(f, simulator.Xcrun)
}

func newCmdDevices(f *cmdutil.Factory, xcrun simulator.Runner) *cobra.Command {
	opts := options{}

	cmd := &cobra.Command{
		Use:     "devices",
		Short:   "List connected iOS simulators",
		Long:    "List all currently booted iOS simulators.",
		Example: `linkctl devices`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(f, xcrun, &opts)
		},
	}

	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Output results as JSON")

	return cmd
}

type devicesJSON struct {
	IOS   []string        `json:"ios"`
	Tools map[string]bool `json:"tools"`
	Error string          `json:"error,omitempty"`
}

func run(f *cmdutil.Factory, xcrun simulator.Runner, opts *options) error {
	booted, listErr := simulator.BootedDevices(xcrun)
	names := make([]string, 0, len(booted))
	for _, d := range booted {
		names = append(names, d.String())
	}

	if opts.asJSON {
		result := devicesJSON{IOS: names, Tools: simulator.CheckToolsAvailable()}
		if listErr != nil {
			result.Error = listErr.Error()
		}
		enc := json.NewEncoder(f.IOStreams.Out)
		enc.SetIndent("", " ")
		if err := enc.Encode(result); err != nil {
			return fmt.Errorf("encoding JSON: %w", err)
		}
	}
	if listErr != nil {
		return fmt.Errorf("devices: %w", listErr)
	}
	if !opts.asJSON {
		reporter.PrintDeviceList(f.IOStreams.Out, f.IOStreams.ColorScheme(), "iOS", names)
	}
	return nil
}
