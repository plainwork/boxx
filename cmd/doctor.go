package cmd

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/plainwork/boxx/engine/bootstrap"
	"github.com/plainwork/boxx/engine/caddy"
	"github.com/plainwork/boxx/engine/dockerx"
	"github.com/plainwork/boxx/engine/envfile"
	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/launcher"
	"github.com/plainwork/boxx/engine/state"
	"github.com/spf13/cobra"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check that this host is ready to run boxx",
	RunE: func(c *cobra.Command, args []string) error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		host := bootstrap.Detect()
		printf("OS:           %s/%s (%s)\n", host.OS, host.Arch, host.Distro)

		if err := dockerx.Ping(ctx); err != nil {
			printBad("Docker:       not reachable (%v)", err)
			if runtime.GOOS == "darwin" {
				printf("              Start Docker Desktop, or install it from docker.com\n")
			} else {
				printf("              Run: boxx bootstrap   to install Docker (Linux/Pi only)\n")
			}
		} else {
			ver, _ := dockerx.ServerVersion(ctx)
			printOK("Docker:       reachable (%s)", ver)
		}

		// boxx-proxy publishes 80 and 443, so while it runs they are in use by us.
		proxyUp, _ := dockerx.ContainerRunning(ctx, caddy.ProxyContainer)
		for _, p := range []int{80, 443} {
			label := fmt.Sprintf("Port %d:", p)
			switch {
			case proxyUp:
				printOK("%-14sserved by %s", label, caddy.ProxyContainer)
			case bootstrap.PortFree(p):
				printOK("%-14sfree", label)
			default:
				printBad("%-14sin use by another program", label)
				if runtime.GOOS == "darwin" {
					printf("              Run: sudo lsof -nP -iTCP:%d -sTCP:LISTEN   to see which\n", p)
				} else {
					printf("              Run: sudo ss -ltnp 'sport = :%d'   to see which\n", p)
				}
			}
		}

		if argv, source, err := envfile.Editor(); err != nil {
			printBad("Editor:       %v", err)
		} else if source == "fallback" {
			printOK("Editor:       %s ($EDITOR not set)", argv[0])
		} else {
			printOK("Editor:       %s (%s)", strings.Join(argv, " "), source)
		}

		if err := state.EnsureDirs(); err != nil {
			printBad("State dir:    %v", err)
		} else {
			printOK("State dir:    %s", state.Root())
		}

		free, total, err := bootstrap.DiskUsage(state.Root())
		if err == nil {
			printf("Disk (state): %s free / %s total\n", human(free), human(total))
		}

		mem, err := bootstrap.MemTotal()
		if err == nil {
			printf("Memory:       %s total\n", human(mem))
		}

		if s, err := state.Load(); err == nil {
			checkHostnames(ctx, s)
			checkLocal(ctx, s, proxyUp)
		}

		return nil
	},
}

// checkHostnames reports hostnames claimed by more than one app, and whether
// the proxy's Caddy is new enough for wildcard hostnames.
func checkHostnames(ctx context.Context, s *state.State) {
	dups := hostnames.Duplicates(s)
	if len(dups) == 0 {
		printOK("Hostnames:    no duplicates")
	}
	hs := keys(dups)
	sort.Strings(hs)
	for _, h := range hs {
		names := []string{}
		for _, o := range dups[h] {
			names = append(names, o.String())
		}
		printBad("Hostnames:    %s is claimed by %s; only %s receives traffic", h, strings.Join(names, " and "), dups[h][0])
		printf("              Run: boxx host rm <app> %s   on the app that shouldn't have it\n", h)
	}

	wildcard := false
	for h := range hostnames.Owners(s) {
		if hostnames.IsWildcard(h) && !caddy.IsLocalHostname(h) {
			wildcard = true
		}
	}
	if !wildcard {
		return
	}
	v, err := caddy.Version(ctx)
	switch {
	case err != nil:
		printBad("Caddy:        could not read version (%v)", err)
	case caddy.SupportsWildcards(v):
		printOK("Caddy:        %s (wildcard hostnames supported)", v)
	default:
		printBad("Caddy:        %s is too old for wildcard hostnames (needs v2.8+)", v)
		printf("              Run: docker pull caddy:2 && docker rm -f %s && boxx proxy start\n", caddy.ProxyContainer)
	}
}

// checkLocal reports on local development: who signs the certificates for
// local hostnames, local hostnames that need a hosts entry, and dev apps
// whose folder or container is gone.
func checkLocal(ctx context.Context, s *state.State, proxyUp bool) {
	var local []string
	for h := range hostnames.Owners(s) {
		if caddy.IsLocalHostname(h) {
			local = append(local, h)
		}
	}
	sort.Strings(local)
	type devApp struct {
		ref, container string
		dev            *state.DevSpec
	}
	var devs []devApp
	for _, k := range sortedKeys(s.Singles) {
		if a := s.Singles[k]; a.Dev != nil {
			devs = append(devs, devApp{k, "boxx-app-" + k + "-" + state.DevColor, a.Dev})
		}
	}
	for _, gk := range sortedKeys(s.Groups) {
		g := s.Groups[gk]
		for _, ak := range sortedKeys(g.Apps) {
			if a := g.Apps[ak]; a.Dev != nil {
				devs = append(devs, devApp{gk + "/" + ak, "boxx-app-" + gk + "-" + ak + "-" + state.DevColor, a.Dev})
			}
		}
	}
	if len(local) == 0 && len(devs) == 0 {
		return
	}

	caDir := caddy.LocalCADir()
	switch {
	case caDir == "":
		printWarn("Local certs:  signed by Caddy's own CA, which this machine doesn't trust yet")
		printf("              Run: brew install mkcert && mkcert -install && boxx proxy start\n")
		if runtime.GOOS == "darwin" {
			printf("              or:  sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain \\\n")
			printf("                     '%s'\n", filepath.Join(state.CaddyDataDir(), "caddy", "pki", "authorities", "local", "root.crt"))
		}
	case proxyUp && caddy.ProxyCADir(ctx) != caDir:
		printWarn("Local certs:  the proxy isn't using the mkcert root in %s", caDir)
		printf("              Run: boxx proxy start   to recreate it with that root\n")
	default:
		printOK("Local certs:  signed by the mkcert root in %s", caDir)
	}

	if launcher.Enabled(s) {
		if _, err := os.Stat(filepath.Join(launcher.Dir(), "index.html")); err != nil {
			printWarn("Launcher:     not written yet")
			printf("              Run: boxx proxy reload\n")
		} else {
			printOK("Launcher:     https://%s", launcher.Hostname)
		}
	}

	for _, h := range local {
		name := strings.TrimPrefix(h, "*.")
		if name == "localhost" || strings.HasSuffix(name, ".localhost") || net.ParseIP(name) != nil {
			continue
		}
		printWarn("Hostnames:    %s only resolves with a hosts entry (.localhost names need none)", h)
		if !hostnames.IsWildcard(h) {
			printf("              Run: printf '127.0.0.1 %s\\n::1 %s\\n' | sudo tee -a /etc/hosts\n", h, h)
		}
	}

	for _, d := range devs {
		if fi, err := os.Stat(d.dev.Dir); err != nil || !fi.IsDir() {
			printBad("Dev app:      %s: folder %s is missing", d.ref, d.dev.Dir)
			printf("              Run: boxx remove %s   if the project is gone\n", d.ref)
			continue
		}
		if up, _ := dockerx.ContainerRunning(ctx, d.container); !up {
			printBad("Dev app:      %s is not running", d.ref)
			printf("              Run: boxx deploy %s   then  boxx logs %s\n", d.ref, d.ref)
			continue
		}
		printOK("Dev app:      %s runs %s", d.ref, tildePath(d.dev.Dir))
	}
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}

func printf(f string, a ...any)    { fmt.Fprintf(os.Stdout, f, a...) }
func printOK(f string, a ...any)   { fmt.Fprintf(os.Stdout, "  ok   "+f+"\n", a...) }
func printBad(f string, a ...any)  { fmt.Fprintf(os.Stdout, "  FAIL "+f+"\n", a...) }
func printWarn(f string, a ...any) { fmt.Fprintf(os.Stdout, "  warn "+f+"\n", a...) }

func human(b uint64) string {
	const u = 1024
	if b < u {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(u), 0
	for n := b / u; n >= u; n /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
