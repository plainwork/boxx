package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/plainwork/boxx/engine/envfile"
	"github.com/plainwork/boxx/engine/installer"
	"github.com/plainwork/boxx/engine/state"
	"github.com/spf13/cobra"
)

var (
	groupHosts     []string
	groupRedirects []string
	groupDB      string
	groupSlug    string
	groupApps    []string // each "<image>=<path>"
	groupDevApps []string // each "<folder>=<path>"
	groupEnvFile string
)

var installGroupCmd = &cobra.Command{
	Use:   "install-group",
	Short: "Install a group of apps behind a single hostname",
	Long: `Install multiple apps behind one hostname, each handling a distinct path prefix.

A group provisions ONE shared database (when --db is given), and each app
receives the same DATABASE_URL.

Each --app is "<image>=<path>". Use "/" for the root path. Each --dev is
"<folder>=<path>": a dev app that runs that project folder with hot reload
(see 'boxx install --help'). Images and dev apps can share a group.

The first --host is the primary hostname; repeat --host for more, and use
--redirect-host for hostnames that should 308-redirect to the primary.

Example:
  boxx install-group \
    --host nurun.example.com --db mysql \
    --app ghcr.io/acme/nurun-next:latest=/ \
    --app ghcr.io/acme/nurun-admin:latest=/admin

  boxx install-group --host nurun.localhost --db mysql \
    --dev ~/Development/nurun=/ \
    --dev ~/Development/nurun-admin=/admin

To add apps to the group later, use 'boxx group add'.`,
	RunE: func(c *cobra.Command, args []string) error {
			primary, aliases, err := hostsFromFlags(groupHosts, groupRedirects)
			if err != nil {
				return err
			}
			if len(groupApps)+len(groupDevApps) == 0 {
				return fmt.Errorf("at least one --app or --dev is required")
			}
			spec := installer.GroupSpec{
				Hostname: primary,
				Aliases:  aliases,
				DBEngine: groupDB,
				Slug:     groupSlug,
			}
			// parse env file once; applied to every app in the group
			var sharedEnv map[string]string
			if groupEnvFile != "" {
				sharedEnv, err = envfile.ParseFile(groupEnvFile)
				if err != nil {
					return fmt.Errorf("--env-file: %w", err)
				}
				for k := range managedKeys {
					delete(sharedEnv, k)
				}
			}
			spec.Apps, err = parseGroupApps(groupApps, groupDevApps, sharedEnv)
			if err != nil {
				return err
			}

			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
			defer cancel()
			g, err := installer.InstallGroup(ctx, spec, func(step, msg string) {
				fmt.Fprintf(os.Stdout, "  [%-5s] %s\n", step, msg)
			})
			if err != nil {
				return err
			}
			printHostNotes(g.Slug, state.HostNames("", g.Aliases))
			return nil
		},
}

func init() {
	installGroupCmd.Flags().StringSliceVar(&groupHosts, "host", nil, "public hostname for the group (required; repeatable, first is primary)")
	installGroupCmd.Flags().StringSliceVar(&groupRedirects, "redirect-host", nil, "hostname that redirects to the primary (repeatable)")
	installGroupCmd.Flags().StringVar(&groupDB, "db", "", "shared database engine: mysql or postgres (optional)")
	installGroupCmd.Flags().StringVar(&groupSlug, "slug", "", "override derived group slug (optional)")
	installGroupCmd.Flags().StringArrayVar(&groupApps, "app", nil, "app to install: \"<image>=<path>\" (repeatable)")
	installGroupCmd.Flags().StringArrayVar(&groupDevApps, "dev", nil, "dev app to install from a folder: \"<folder>=<path>\" (repeatable)")
	installGroupCmd.Flags().StringVar(&groupEnvFile, "env-file", "", "path to a .env file injected into every app in the group (optional)")
	rootCmd.AddCommand(installGroupCmd)
}
