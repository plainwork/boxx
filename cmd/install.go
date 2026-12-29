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
	installHosts     []string
	installRedirects []string
	installDB        string
	installSlug      string
	installEnvFile   string
	installDev       string
	installDevPort   int
	installDevCmd    string
	installDevImage  string
)

var installCmd = &cobra.Command{
	Use:   "install <image> | --dev <folder>",
	Short: "Install a single app from a docker image, or a dev app from a folder",
	Long: `Install a single app behind the boxx Caddy proxy.

The image must follow the boxx contract:
  • listens on port 80
  • serves GET /up returning 2xx
  • persists data under /storage
  • reads DATABASE_URL when --db is given

The first --host is the primary hostname. Repeat --host to serve the app on
more hostnames (including wildcards like *.example.com), and use
--redirect-host for hostnames that should 308-redirect to the primary.

With --dev, boxx runs a project folder instead of an image (a dev app): the
folder is mounted into a runtime container that runs the project's own dev
command, so saving a file hot-reloads like it does on your machine. boxx
detects the runtime and command from package.json and the lockfile, and gives
the dev server $PORT (3000 unless --port says otherwise). The hostname
defaults to <folder>.localhost, served over https with a local certificate.

Example:
  boxx install ghcr.io/acme/nurun-next:latest --host nurun.example.com --db mysql
  boxx install ghcr.io/acme/saas:latest --host example.com --host '*.example.com' --redirect-host www.example.com
  boxx install --dev ~/Development/stored --db mysql
  boxx install --dev ~/Development/cover-calc --host covers.localhost
  boxx install --dev ~/Development/barded --port 4000`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(c *cobra.Command, args []string) error {
		var dev *state.DevSpec
		switch {
		case installDev != "" && len(args) > 0:
			return fmt.Errorf("give an image or --dev <folder>, not both")
		case installDev != "":
			dev = &state.DevSpec{Dir: installDev, Port: installDevPort, Cmd: installDevCmd, Image: installDevImage}
		case len(args) == 0:
			return fmt.Errorf("an image is required (or --dev <folder> for a dev app)")
		case installDevPort != 0 || installDevCmd != "" || installDevImage != "":
			return fmt.Errorf("--port, --cmd and --dev-image only apply with --dev")
		}
		var primary string
		var aliases []state.Host
		var err error
		if dev != nil && len(installHosts) == 0 {
			// Hostname defaults to <slug>.localhost; only redirects can be given.
			_, aliases, _ = hostsFromFlags([]string{""}, installRedirects)
		} else if primary, aliases, err = hostsFromFlags(installHosts, installRedirects); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()

		image := ""
		if dev == nil {
			image = args[0]
		}
		spec := installer.SingleSpec{
			Dev:      dev,
			Image:    image,
			Hostname: primary,
			Aliases:  aliases,
			DBEngine: installDB,
			Slug:     installSlug,
		}
		if installEnvFile != "" {
			env, err := envfile.ParseFile(installEnvFile)
			if err != nil {
				return fmt.Errorf("--env-file: %w", err)
			}
			for k := range managedKeys {
				delete(env, k)
			}
			spec.Env = env
		}
		app, err := installer.InstallSingle(ctx, spec, func(step, msg string) {
			fmt.Fprintf(os.Stdout, "  [%-5s] %s\n", step, msg)
		})
		if err != nil {
			return err
		}
		printHostNotes(app.Slug, state.HostNames("", app.Aliases))
		return nil
	},
}

func init() {
	installCmd.Flags().StringSliceVar(&installHosts, "host", nil, "public hostname for the app (required; repeatable, first is primary)")
	installCmd.Flags().StringSliceVar(&installRedirects, "redirect-host", nil, "hostname that redirects to the primary (repeatable)")
	installCmd.Flags().StringVar(&installDB, "db", "", "provision a database: mysql or postgres (optional)")
	installCmd.Flags().StringVar(&installSlug, "slug", "", "override derived app slug (optional)")
	installCmd.Flags().StringVar(&installEnvFile, "env-file", "", "path to a .env file to inject into the container (optional)")
	installCmd.Flags().StringVar(&installDev, "dev", "", "install a dev app: run this project folder with hot reload instead of an image")
	installCmd.Flags().IntVar(&installDevPort, "port", 0, "dev app: port the dev server listens on, passed as $PORT (default 3000)")
	installCmd.Flags().StringVar(&installDevCmd, "cmd", "", "dev app: shell command to run in the folder (default: detected, e.g. \"bun install && exec bun run dev\")")
	installCmd.Flags().StringVar(&installDevImage, "dev-image", "", "dev app: runtime image (default: detected, e.g. oven/bun:1)")
	rootCmd.AddCommand(installCmd)
}
