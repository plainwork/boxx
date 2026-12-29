package caddy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/launcher"
	"github.com/plainwork/boxx/engine/state"
)

// IsLocalHostname reports whether a hostname is a local-only name that
// public ACME (Let's Encrypt) cannot issue a certificate for. See hostnames.IsLocal.
func IsLocalHostname(h string) bool { return hostnames.IsLocal(h) }

// AskAddr is where the in-container on-demand TLS permission endpoint listens.
// It is served by Caddy itself and never published outside the container.
const AskAddr = "127.0.0.1:5555"

// site is one app (single or group) as the proxy sees it.
type site struct {
	primary  string
	aliases  []state.Host
	handlers []any
	noIPLog  []string
}

// BuildConfig produces the full Caddy JSON config that reflects boxx state.
//
// Layout:
//   - One HTTPS server "srv0" listening on :443 (Caddy auto-redirects :80 → :443)
//   - automatic_https enabled (Let's Encrypt)
//   - One route per app matching its exact hostnames (host matcher →
//     reverse_proxy to the live container; groups get sub-routes per path)
//   - One route per wildcard hostname, after all exact routes so an exact
//     name on one app wins over a wildcard on another
//   - Redirect aliases get a route that 308s to the app's primary hostname
//   - A hostname claimed by two apps goes to the first one only (singles
//     before groups, by slug); `boxx doctor` reports the duplicate
//   - Public wildcards get certificates on demand, gated by the "ask" server
//   - Local hostnames (.localhost, .test, …) get certificates from Caddy's
//     internal CA, which is the mkcert root when the proxy has one mounted
//   - Hostnames with IP logging off are logged without the visitor (logging.go)
//
// We always emit a complete config so /load is fully idempotent.
func BuildConfig(s *state.State) map[string]any { return BuildConfigWith(s, Options{}) }

// Options are facts about the running proxy that the config depends on.
type Options struct {
	// LocalCA is true when the proxy has a CA root mounted at LocalCAMount,
	// which then signs the certificates for local hostnames.
	LocalCA bool
	// Launcher serves the launcher page (engine/launcher) on launcher.Hostname.
	Launcher bool
}

// BuildConfigWith is BuildConfig for a proxy described by opts.
func BuildConfigWith(s *state.State, opts Options) map[string]any {
	sites := []site{}

	// Singles: live container over boxx_net, on port 80 (a dev app: its dev server port).
	for _, slug := range sortedKeys(s.Singles) {
		app := s.Singles[slug]
		dial := containerName(slug, app.LiveColor) + ":" + strconv.Itoa(state.UpstreamPort(app.Dev))
		sites = append(sites, site{app.Hostname, app.Aliases, []any{pathHandler("", dial)}, app.NoIPLog})
	}

	// Groups: sub-routes per app path, longest-prefix first.
	for _, gslug := range sortedKeys(s.Groups) {
		g := s.Groups[gslug]
		appSlugs := sortedKeys(g.Apps)
		// longer paths first so /admin matches before /
		sort.SliceStable(appSlugs, func(i, j int) bool {
			return len(g.Apps[appSlugs[i]].Path) > len(g.Apps[appSlugs[j]].Path)
		})
		handlers := []any{}
		for _, aslug := range appSlugs {
			a := g.Apps[aslug]
			dial := containerName(gslug+"-"+aslug, a.LiveColor) + ":" + strconv.Itoa(state.UpstreamPort(a.Dev))
			handlers = append(handlers, pathHandler(a.Path, dial))
		}
		sites = append(sites, site{g.Hostname, g.Aliases, handlers, g.NoIPLog})
	}

	routes := []any{}
	wildRoutes := map[string]map[string]any{}
	claimed := map[string]bool{}
	localHosts := []string{}
	if opts.Launcher {
		// First, so no app (even a *.localhost wildcard) can take it.
		claimed[launcher.Hostname] = true
		localHosts = append(localHosts, launcher.Hostname)
		routes = append(routes, hostRoute([]string{launcher.Hostname}, []any{launcherHandler()}))
	}
	onDemand := []string{}
	ipHosts, anyNoIP := []string{}, false // hostnames that log IPs, and whether any doesn't
	for _, st := range sites {
		if st.primary == "" {
			continue
		}
		var served, redirects []string
		all := append([]state.Host{{Name: st.primary}}, st.aliases...)
		for _, h := range all {
			if claimed[h.Name] {
				continue
			}
			claimed[h.Name] = true
			if slices.Contains(st.noIPLog, h.Name) {
				anyNoIP = true
			} else {
				ipHosts = append(ipHosts, h.Name)
			}
			switch {
			case IsLocalHostname(h.Name):
				localHosts = append(localHosts, h.Name)
			case hostnames.IsWildcard(h.Name):
				onDemand = append(onDemand, h.Name)
			}
			handlers := st.handlers
			if h.Redirect {
				handlers = []any{redirectHandler(st.primary)}
			}
			switch {
			case hostnames.IsWildcard(h.Name):
				wildRoutes[h.Name] = hostRoute([]string{h.Name}, handlers)
			case h.Redirect:
				redirects = append(redirects, h.Name)
			default:
				served = append(served, h.Name)
			}
		}
		if len(served) > 0 {
			routes = append(routes, hostRoute(served, st.handlers))
		}
		if len(redirects) > 0 {
			routes = append(routes, hostRoute(redirects, []any{redirectHandler(st.primary)}))
		}
	}

	// Wildcards after every exact host; more specific (more labels) first.
	wilds := sortedKeys(wildRoutes)
	sort.SliceStable(wilds, func(i, j int) bool {
		return strings.Count(wilds[i], ".") > strings.Count(wilds[j], ".")
	})
	for _, w := range wilds {
		routes = append(routes, wildRoutes[w])
	}

	servers := map[string]any{
		"srv0": map[string]any{
			"listen":          []string{":443"},
			"automatic_https": map[string]any{"disable": false},
			"routes":          routes,
			"logs":            serverLogs(ipHosts, anyNoIP),
		},
	}
	apps := map[string]any{
		"http": map[string]any{"servers": servers},
		"pki":  localPKI(opts.LocalCA),
	}
	// Local-only hostnames (.localhost, .local, .test, IPs, …) can't get a
	// Let's Encrypt certificate, so Caddy's internal CA issues theirs.
	policies := []any{}
	if len(localHosts) > 0 {
		policies = append(policies, map[string]any{
			"subjects": localHosts,
			"issuers":  []any{map[string]any{"module": "internal"}},
		})
	}
	automation := map[string]any{}
	if len(onDemand) > 0 {
		servers["ask"] = askServer(onDemand)
		automation["on_demand"] = onDemandPermission()
		policies = append(policies, map[string]any{"subjects": onDemand, "on_demand": true})
	}
	if len(policies) > 0 {
		automation["policies"] = policies
		apps["tls"] = map[string]any{"automation": automation}
	}

	return map[string]any{
		"admin": map[string]any{
			"listen": "0.0.0.0:2019",
		},
		"logging": map[string]any{
			"logs": logSinks(anyNoIP),
		},
		"apps": apps,
	}
}

// onDemandPermission gates on-demand certificates, which public wildcard
// hostnames get one subdomain at a time on the first TLS handshake, on the
// ask server approving the name. This avoids wildcard certificates, which
// need a DNS-provider plugin.
func onDemandPermission() map[string]any {
	return map[string]any{
		"permission": map[string]any{
			"module":   "http",
			"endpoint": "http://" + AskAddr + "/ask",
		},
	}
}

// localPKI configures Caddy's internal CA. It never tries to install its root
// into the container's trust store, which would be pointless. With a mounted
// CA (the mkcert root, already trusted on this machine), that root signs the
// local certificates directly; otherwise Caddy makes its own root under /data.
func localPKI(mounted bool) map[string]any {
	ca := map[string]any{"install_trust": false}
	if mounted {
		// The mkcert root is also the intermediate: it has pathlen:0, so it
		// may only sign leaf certificates itself. A Caddy-made intermediate
		// under it makes macOS reject the chain ("PathLengthConstraint
		// exceeded"), even though OpenSSL-based clients accept it.
		pair := map[string]any{
			"certificate": LocalCAMount + "/rootCA.pem",
			"private_key": LocalCAMount + "/rootCA-key.pem",
			"format":      "pem_file",
		}
		ca["root"] = pair
		ca["intermediate"] = pair
	}
	return map[string]any{"certificate_authorities": map[string]any{"local": ca}}
}

// askServer answers Caddy's on-demand permission check: 200 when ?domain=
// is exactly one label under a configured wildcard, 403 otherwise.
func askServer(wildcards []string) map[string]any {
	routes := []any{}
	for _, w := range wildcards {
		re := `^[a-z0-9-]+` + regexp.QuoteMeta(hostnames.WildcardSuffix(w)) + `$`
		routes = append(routes, map[string]any{
			"match": []any{map[string]any{
				"vars_regexp": map[string]any{
					"{http.request.uri.query.domain}": map[string]any{"pattern": re},
				},
			}},
			"handle":   []any{map[string]any{"handler": "static_response", "status_code": 200}},
			"terminal": true,
		})
	}
	routes = append(routes, map[string]any{
		"handle": []any{map[string]any{"handler": "static_response", "status_code": 403}},
	})
	return map[string]any{
		"listen":          []string{AskAddr},
		"automatic_https": map[string]any{"disable": true},
		"routes":          routes,
	}
}

// launcherHandler serves the launcher page boxx writes into the proxy's
// /config mount, never cached so a new app shows up on the next load.
func launcherHandler() map[string]any {
	return map[string]any{
		"handle": []any{
			map[string]any{
				"handler":  "headers",
				"response": map[string]any{"set": map[string]any{"Cache-Control": []string{"no-store"}}},
			},
			map[string]any{"handler": "file_server", "root": launcher.ProxyDir},
		},
	}
}

// redirectHandler 308s to the same path on the primary hostname.
func redirectHandler(primary string) map[string]any {
	return map[string]any{
		"handle": []any{
			map[string]any{
				"handler":     "static_response",
				"status_code": 308,
				"headers": map[string]any{
					"Location": []string{"{http.request.scheme}://" + primary + "{http.request.uri}"},
				},
			},
		},
	}
}

// hostRoute wraps a list of handlers in a host matcher.
func hostRoute(hosts []string, handlers []any) map[string]any {
	return map[string]any{
		"match": []any{
			map[string]any{"host": hosts},
		},
		"handle": []any{
			map[string]any{
				"handler": "subroute",
				"routes":  handlers,
			},
		},
		"terminal": true,
	}
}

// pathHandler returns a route entry that reverse-proxies a path prefix to dial.
// path == "" or "/" means "match anything".
func pathHandler(path, dial string) map[string]any {
	r := map[string]any{
		"handle": []any{
			map[string]any{
				"handler":   "reverse_proxy",
				"upstreams": []any{map[string]any{"dial": dial}},
			},
		},
	}
	if path != "" && path != "/" {
		// Match both the exact prefix ("/admin") and any sub-path ("/admin/*").
		// Then rewrite to strip the prefix so the app sees "/" internally.
		prefix := strings.TrimRight(path, "/")
		r["match"] = []any{map[string]any{"path": []string{prefix, prefix + "/*"}}}
		r["handle"] = []any{
			map[string]any{
				"handler":            "rewrite",
				"strip_path_prefix": prefix,
			},
			map[string]any{
				"handler":   "reverse_proxy",
				"upstreams": []any{map[string]any{"dial": dial}},
			},
		}
	}
	return r
}

// containerName mirrors installer convention: boxx-app-<slug>-<color>
func containerName(slug, color string) string {
	if color == "" {
		color = "blue"
	}
	return "boxx-app-" + slug + "-" + color
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// writeInitialConfig writes a minimal /config/caddy.json on the host so the
// proxy container has something to load on first start.
func writeInitialConfig() error {
	cfg := map[string]any{
		"admin": map[string]any{"listen": "0.0.0.0:2019"},
		"apps": map[string]any{
			"http": map[string]any{
				"servers": map[string]any{
					"srv0": map[string]any{
						"listen": []string{":443"},
						"routes": []any{},
					},
				},
			},
		},
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(state.CaddyConfigDir(), "caddy.json"), b, 0o644)
}
