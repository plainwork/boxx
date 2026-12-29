package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/plainwork/boxx/engine/installer"
	"github.com/spf13/cobra"
)

var reinstallCmd = &cobra.Command{
	Use:   "reinstall <slug>",
	Short: "Reinstall a dev app's dependencies from scratch",
	Long: `Delete a dev app's node_modules volume and recreate its container, so the
dev command installs every dependency again. Use it after changing
dependencies, or when node_modules is in a bad state.

A plain 'boxx deploy <slug>' also recreates a dev app, but keeps node_modules.

For grouped apps use "<group>/<app>" form.`,
	Args: cobra.ExactArgs(1),
	RunE: func(c *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		return installer.Reinstall(ctx, args[0], func(step, msg string) {
			fmt.Fprintf(os.Stdout, "  [%-5s] %s\n", step, msg)
		})
	},
}

func init() {
	rootCmd.AddCommand(reinstallCmd)
}
