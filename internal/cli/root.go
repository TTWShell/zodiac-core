// Package cli implements the Zodiac developer commands.
package cli

import (
	"cmp"
	"runtime/debug"

	"github.com/spf13/cobra"

	"github.com/TTWShell/zodiac-core/internal/scaffold"
)

// Execute runs the Zodiac developer CLI.
func Execute() error {
	return newRootCommand(builtCoreVersion()).Execute()
}

func newRootCommand(coreVersion string) *cobra.Command {
	cmd := &cobra.Command{
		Use:           "zodiac",
		Short:         "Create Go services with ZodiacCore conventions",
		Version:       cmp.Or(coreVersion, "(devel)"),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.AddCommand(newProjectCommand(coreVersion), newSkillCommand())
	return cmd
}

func builtCoreVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Path == scaffold.CoreModule && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return ""
}
