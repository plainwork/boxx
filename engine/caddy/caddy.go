// Package caddy manages the boxx edge proxy:
//
//   - Ensure() makes sure a "boxx-proxy" container is running with our initial
//     config (Admin API on 127.0.0.1:2019, empty HTTP server on :80/:443),
//     with the mkcert root mounted when this machine has one.
//   - Apply(state) builds the full Caddy JSON config from boxx state and POSTs
//     it to /load — atomic replace, no restart. Every change (install, deploy
//     blue/green flip, hostname edits, remove) goes through Apply.
//
// We only ever talk to Caddy via 127.0.0.1:2019; the Admin API is never
// exposed off-host.
package caddy

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/plainwork/boxx/engine/dockerx"
	"github.com/plainwork/boxx/engine/state"
)

// Network is the user-defined bridge that all boxx-managed containers share.
const Network = "boxx_net"

// ProxyContainer is the name of the Caddy container.
const ProxyContainer = "boxx-proxy"

// AdminAddr is where the Caddy Admin API is published on the host loopback.
const AdminAddr = "127.0.0.1:2019"

// Ensure makes sure the network and proxy container exist and are running.
// Safe to call repeatedly. Does not modify route configuration — call Apply for that.
func Ensure(ctx context.Context, image string) error {
	if image == "" {
		image = "caddy:2"
	}
	if err := dockerx.NetworkEnsure(ctx, Network); err != nil {
		return err
	}

	caDir, bind := LocalCADir(), BindAddr()
	running, err := dockerx.ContainerRunning(ctx, ProxyContainer)
	if err != nil {
		return err
	}
	if running && proxyCurrent(ctx, caDir, bind) {
		return nil
	}

	exists, err := dockerx.ContainerExists(ctx, ProxyContainer)
	if err != nil {
		return err
	}
	if exists {
		// Stopped, or started with a different CA or bind address. Caddy keeps
		// its certificates in /data and boxx re-applies routes after Ensure.
		if err := dockerx.Rm(ctx, ProxyContainer); err != nil {
			return err
		}
	}

	// A fresh proxy starts from the initial config, not Caddy's autosave of
	// the last one, which may name a CA that is no longer mounted. Callers
	// apply the routes right after Ensure.
	_ = os.Remove(filepath.Join(state.CaddyConfigDir(), "caddy", "autosave.json"))
	// Certificates for local hostnames may be signed by a CA this proxy no
	// longer uses; they are reissued in milliseconds, so drop them. Let's
	// Encrypt certificates live elsewhere under /data and are kept.
	_ = os.RemoveAll(filepath.Join(state.CaddyDataDir(), "caddy", "certificates", "local"))
	if err := writeInitialConfig(); err != nil {
		return err
	}

	volumes := map[string]string{
		state.CaddyDataDir():   "/data",
		state.CaddyConfigDir(): "/config",
	}
	if caDir != "" {
		volumes[caDir] = LocalCAMount + ":ro"
	}
	if err := dockerx.Run(ctx, dockerx.RunOpts{
		Name:    ProxyContainer,
		Image:   image,
		Network: Network,
		Restart: "unless-stopped",
		Ports: map[string]string{
			bind + ":80":     "80",
			bind + ":443":    "443",
			"127.0.0.1:2019": "2019",
		},
		Volumes: volumes,
		Labels:  map[string]string{labelCA: caDir, labelBind: bind},
		// --resume: after a reboot or Docker restart Caddy reloads the last
		// applied config (its autosave in /config), so every route comes back.
		Cmd: []string{"caddy", "run", "--config", "/config/caddy.json", "--resume"},
	}); err != nil {
		return err
	}

	// Wait until the Admin API answers.
	return waitAdminReady(ctx, 30*time.Second)
}

// Version returns the Caddy version running in the proxy container, like "v2.11.4".
func Version(ctx context.Context) (string, error) {
	out, err := dockerx.Exec(ctx, ProxyContainer, "caddy", "version")
	if err != nil {
		return "", err
	}
	v, _, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	return v, nil
}

// SupportsWildcards reports whether a Caddy version understands the on-demand
// TLS "permission" setting boxx uses for wildcard hostnames (added in v2.8).
func SupportsWildcards(version string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimPrefix(version, "v"), "%d.%d", &major, &minor); err != nil {
		return false
	}
	return major > 2 || major == 2 && minor >= 8
}

// Status reports whether the proxy container is running.
func Status(ctx context.Context) (running bool, err error) {
	return dockerx.ContainerRunning(ctx, ProxyContainer)
}
