package cmd

import (
	"fmt"
	"runtime"

	"github.com/3leaps/docpresser/internal/buildinfo"
	"github.com/fulmenhq/gofulmen/appidentity"
	"github.com/fulmenhq/gofulmen/crucible"
	"github.com/spf13/cobra"
)

var (
	commit    = "unknown"
	buildDate = "unknown"
)

// SetVersionInfo sets the version information (called from main). The
// version printed is buildinfo.Version(): the link-time version when set,
// otherwise the module version Go recorded (for example by go install).
func SetVersionInfo(v, c, b string) {
	buildinfo.SetVersion(v)
	commit = c
	buildDate = b
}

func newVersionCmd(identity *appidentity.Identity) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Long:  `Print the version information for the tool, including commit and build date.`,
		Run: func(cmd *cobra.Command, args []string) {
			extended, _ := cmd.Flags().GetBool("extended")
			if extended {
				helperVersion := crucible.GetVersion()
				fmt.Printf("Application:     %s\n", identity.BinaryName)
				fmt.Printf("Version:         %s\n", buildinfo.Version())
				fmt.Printf("Commit:          %s\n", commit)
				fmt.Printf("Build Date:      %s\n", buildDate)
				fmt.Printf("Go Version:      %s\n", runtime.Version())
				fmt.Printf("Gofulmen:        v%s\n", helperVersion.Gofulmen)
				fmt.Printf("Fulmen Crucible: v%s\n", helperVersion.Crucible)
			} else {
				fmt.Printf("%s %s\n", identity.BinaryName, buildinfo.Version())
			}
		},
	}

	cmd.Flags().BoolP("extended", "e", false, "show extended version information")
	return cmd
}
