package open

import (
	"encoding/json"
	"fmt"

	"github.com/space-code/linkctl/internal/models"
	"github.com/space-code/linkctl/internal/parser"
	"github.com/space-code/linkctl/internal/simulator"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/spf13/cobra"
)

type options struct {
	device string
	asJSON bool
}

func NewCmdOpen(f *cmdutil.Factory) *cobra.Command {
	return newCmdOpen(f, simulator.Xcrun)
}

func newCmdOpen(f *cmdutil.Factory, xcrun simulator.Runner) *cobra.Command {
	opts := &options{}

	cmd := &cobra.Command{
		Use:   "open <link>",
		Short: "Open a deep link in a booted iOS simulator",
		Long: `Opens a deep link in a booted iOS simulator, as if the user had tapped it.

Success means that the simulator accepted the link. It does not tell which app
opened it: an https link falls back to Safari when no app claims it.

Exits with code 0 when the link was accepted, 1 otherwise.`,
		Args: cobra.ExactArgs(1),
		Example: `  linkctl open "myapp://profile/42"
  linkctl open https://example.com/profile --device "iPhone 17"
  linkctl open "myapp://profile" --json`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return run(f, xcrun, args[0], opts)
		},
	}

	cmd.Flags().StringVarP(&opts.device, "device", "d", "", "Name or UDID of a booted simulator (required when several are booted)")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false, "Output results as JSON")

	return cmd
}

func run(f *cmdutil.Factory, xcrun simulator.Runner, rawLink string, opts *options) error {
	link, err := normalizeLink(rawLink)
	if err != nil {
		return fmt.Errorf("invalid link: %w", err)
	}

	booted, err := simulator.BootedDevices(xcrun)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	device, err := simulator.SelectDevice(booted, opts.device)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}

	openErr := simulator.OpenURL(xcrun, device.UDID, link)

	if opts.asJSON {
		result := models.SimulationResult{
			Platform:   "iOS",
			DeviceID:   device.UDID,
			DeviceName: device.Name,
			Success:    openErr == nil,
		}
		if openErr != nil {
			result.Error = openErr.Error()
		}
		enc := json.NewEncoder(f.IOStreams.Out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			return fmt.Errorf("encoding JSON: %w", err)
		}
	}

	if openErr != nil {
		return fmt.Errorf("cannot open %s on %s: %w", link, device, openErr)
	}
	if !opts.asJSON {
		cs := f.IOStreams.ColorScheme()
		fmt.Fprintf(f.IOStreams.Out, "%s Opened %s on %s\n", cs.Green("✓"), link, device)
	}
	return nil
}

// normalizeLink adds https:// to links without a scheme, like the other commands.
// Links with a scheme are passed through untouched, because the app under test
// must receive exactly what the user typed (DeepLink.Raw has a lowercase host).
func normalizeLink(raw string) (string, error) {
	link := parser.WithScheme(raw)
	if parser.HasCustomScheme(link) {
		// Apps accept links that are not valid URLs for Go, such as
		// "myapp://room:lobby". The simulator has the final say.
		return link, nil
	}
	if _, err := parser.Parse(link); err != nil {
		return "", err
	}
	return link, nil
}
