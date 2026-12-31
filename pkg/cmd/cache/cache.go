package cache

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/space-code/linkctl/internal/simulator"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/spf13/cobra"
)

type Options struct {
	Factory *cmdutil.Factory

	Platform   string
	Device     string
	JSONOutput bool
}

type ResetResult struct {
	Success  bool   `json:"success"`
	Platform string `json:"platform"`
	// Device is the UDID of the simulator, or the --device value if none was selected.
	Device     string `json:"device,omitempty"`
	DeviceName string `json:"device_name,omitempty"`
	Message    string `json:"message"`
	Error      string `json:"error,omitempty"`
}

func NewCmdCacheReset(f *cmdutil.Factory) *cobra.Command {
	return newCmdCacheReset(f, simulator.Xcrun)
}

func newCmdCacheReset(f *cmdutil.Factory, xcrun simulator.Runner) *cobra.Command {
	opts := &Options{
		Factory: f,
	}

	cmd := &cobra.Command{
		Use:   "cache-reset",
		Short: "Clear the universal links cache of a booted iOS simulator",
		Long: `Makes a booted iOS simulator forget the apple-app-site-association files it has
cached, for example after the file on the server has changed.

Apple's CDN has its own cache and may still serve an older file afterwards.

Exits with code 0 when the cache was cleared, 1 otherwise.`,
		Example: `  linkctl cache-reset --platform ios
  linkctl cache-reset --platform ios --device "iPhone 17"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCacheReset(xcrun, opts)
		},
	}

	cmd.Flags().StringVarP(&opts.Platform, "platform", "p", "ios", "Platform to clear the cache for, only ios is supported")
	cmd.Flags().StringVarP(&opts.Device, "device", "d", "", "Name or UDID of a booted simulator (required when several are booted)")
	cmd.Flags().BoolVar(&opts.JSONOutput, "json", false, "Output result as JSON")

	_ = cmd.MarkFlagRequired("platform")

	return cmd
}

func runCacheReset(xcrun simulator.Runner, opts *Options) error {
	result := &ResetResult{
		Platform: strings.ToLower(strings.TrimSpace(opts.Platform)),
		Device:   opts.Device,
	}

	var resetErr error
	switch result.Platform {
	case "ios":
		resetErr = resetIOS(xcrun, opts.Device, result)
		result.Message = "Successfully reset iOS Universal Links cache"
		if resetErr != nil {
			result.Message = "Failed to reset iOS Universal Links cache"
		}
	default:
		resetErr = fmt.Errorf("unsupported platform '%s': must be 'ios'", opts.Platform)
		result.Message = "Validation error"
	}

	result.Success = resetErr == nil
	if resetErr != nil {
		result.Error = resetErr.Error()
	}

	if opts.JSONOutput {
		enc := json.NewEncoder(opts.Factory.IOStreams.Out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			return fmt.Errorf("encoding JSON: %w", err)
		}
	}

	if resetErr != nil {
		return fmt.Errorf("cache-reset: %w", resetErr)
	}
	if !opts.JSONOutput {
		ios := opts.Factory.IOStreams
		fmt.Fprintf(ios.Out, "✔ %s\n", ios.ColorScheme().Green(result.Message))
		fmt.Fprintf(ios.Out, "  └─ Target Device: %s (%s)\n", result.DeviceName, result.Device)
	}
	return nil
}

// resetIOS resets the cache of the simulator matching filter and records it in result.
func resetIOS(xcrun simulator.Runner, filter string, result *ResetResult) error {
	booted, err := simulator.BootedDevices(xcrun)
	if err != nil {
		return err
	}
	device, err := simulator.SelectDevice(booted, filter)
	if err != nil {
		return err
	}
	result.Device, result.DeviceName = device.UDID, device.Name

	if err := simulator.ResetUniversalLinksCache(xcrun, device.UDID); err != nil {
		return fmt.Errorf("%s: %w", device, err)
	}
	return nil
}
