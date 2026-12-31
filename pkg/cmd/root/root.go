package root

import (
	cacheCmd "github.com/space-code/linkctl/pkg/cmd/cache"
	checkCmd "github.com/space-code/linkctl/pkg/cmd/check"
	debugCmd "github.com/space-code/linkctl/pkg/cmd/debug"
	devicesCmd "github.com/space-code/linkctl/pkg/cmd/devices"
	openCmd "github.com/space-code/linkctl/pkg/cmd/open"
	scanCmd "github.com/space-code/linkctl/pkg/cmd/scan"
	validateCmd "github.com/space-code/linkctl/pkg/cmd/validate"
	versionCmd "github.com/space-code/linkctl/pkg/cmd/version"
	"github.com/space-code/linkctl/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func NewCmdRoot(f *cmdutil.Factory, appVersion string) (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:           "linkctl",
		Short:         "Mobile Deep Link Debugger",
		Long:          "linkctl - debug iOS universal links and custom URL schemes.",
		Version:       appVersion,
		SilenceErrors: true, // printed once by internal/cmd
		SilenceUsage:  true,
		Annotations: map[string]string{
			"versionInfo": versionCmd.Format(appVersion),
		},
	}

	cmd.SetVersionTemplate(versionCmd.Format(appVersion))

	cmd.AddCommand(versionCmd.NewCmdVersion(f))
	cmd.AddCommand(devicesCmd.NewCmdDevices(f))
	cmd.AddCommand(checkCmd.NewCmdCheck(f))
	cmd.AddCommand(debugCmd.NewCmdDebug(f))
	cmd.AddCommand(scanCmd.NewCmdScan(f))
	cmd.AddCommand(openCmd.NewCmdOpen(f))
	cmd.AddCommand(validateCmd.NewCmdValidate(f))
	cmd.AddCommand(cacheCmd.NewCmdCacheReset(f))

	return cmd, nil
}
