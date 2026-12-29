package caddy

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/plainwork/boxx/engine/state"
)

// route is the subset of a Caddy route the tests look at.
type route struct {
	Match []struct {
		Host []string `json:"host"`
	} `json:"match"`
	Handle []struct {
		Handler string `json:"handler"`
		Routes  []struct {
			Handle []struct {
				Handler    string              `json:"handler"`
				StatusCode int                 `json:"status_code"`
				Headers    map[string][]string `json:"headers"`
				Upstreams  []struct {
					Dial string `json:"dial"`
				} `json:"upstreams"`
			} `json:"handle"`
		} `json:"routes"`
	} `json:"handle"`
}

type keyPair struct {
	Certificate string `json:"certificate"`
	PrivateKey  string `json:"private_key"`
}

type config struct {
	Apps struct {
		HTTP struct {
			Servers map[string]struct {
				Listen         []string       `json:"listen"`
				AutomaticHTTPS map[string]any `json:"automatic_https"`
				Routes         []route        `json:"routes"`
			} `json:"servers"`
		} `json:"http"`
		TLS *struct {
			Automation struct {
				OnDemand *struct{} `json:"on_demand"`
				Policies []struct {
					Subjects []string `json:"subjects"`
					OnDemand bool     `json:"on_demand"`
					Issuers  []struct {
						Module string `json:"module"`
					} `json:"issuers"`
				} `json:"policies"`
			} `json:"automation"`
		} `json:"tls"`
		PKI struct {
			CAs map[string]struct {
				InstallTrust *bool `json:"install_trust"`
				Root         *keyPair `json:"root"`
				Intermediate *keyPair `json:"intermediate"`
			} `json:"certificate_authorities"`
		} `json:"pki"`
	} `json:"apps"`
}

func build(t *testing.T, s *state.State) config {
	t.Helper()
	return buildWith(t, s, Options{})
}

func buildWith(t *testing.T, s *state.State, opts Options) config {
	t.Helper()
	if s.Singles == nil {
		s.Singles = map[string]state.Single{}
	}
	if s.Groups == nil {
		s.Groups = map[string]state.Group{}
	}
	b, err := json.Marshal(BuildConfigWith(s, opts))
	if err != nil {
		t.Fatal(err)
	}
	var c config
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (r route) hosts() []string { return r.Match[0].Host }

// target describes where a route sends traffic: "dial:<upstream>" or
// "308:<location>".
func (r route) target() string {
	for _, h := range r.Handle[0].Routes[0].Handle {
		switch h.Handler {
		case "static_response":
			return "308:" + h.Headers["Location"][0]
		case "reverse_proxy":
			return "dial:" + h.Upstreams[0].Dial
		}
	}
	return ""
}

func summarize(c config) [][2]any {
	var out [][2]any
	for _, r := range c.Apps.HTTP.Servers["srv0"].Routes {
		out = append(out, [2]any{r.hosts(), r.target()})
	}
	return out
}

func TestBuildConfigLegacyState(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"b": {Hostname: "b.example.com", LiveColor: "green"},
			"a": {Hostname: "a.example.com"},
		},
		Groups: map[string]state.Group{
			"g": {Hostname: "g.example.com", Apps: map[string]state.GroupApp{
				"web":   {Path: "/", LiveColor: "blue"},
				"admin": {Path: "/admin", LiveColor: "blue"},
			}},
		},
	})
	want := [][2]any{
		{[]string{"a.example.com"}, "dial:boxx-app-a-blue:80"},
		{[]string{"b.example.com"}, "dial:boxx-app-b-green:80"},
		{[]string{"g.example.com"}, "dial:boxx-app-g-admin-blue:80"},
	}
	if got := summarize(c); !reflect.DeepEqual(got, want) {
		t.Errorf("routes = %v\nwant %v", got, want)
	}
	if c.Apps.TLS != nil || len(c.Apps.HTTP.Servers) != 1 {
		t.Errorf("legacy state should produce only srv0 and no tls app")
	}
}

func TestBuildConfigAliases(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"saas": {Hostname: "example.com", Aliases: []state.Host{
				{Name: "*.example.com"},
				{Name: "www.example.com", Redirect: true},
				{Name: "app.example.net"},
			}},
			"api":  {Hostname: "api.example.com"},
			"deep": {Hostname: "deep.example.org", Aliases: []state.Host{{Name: "*.x.example.com"}}},
		},
	})
	want := [][2]any{
		{[]string{"api.example.com"}, "dial:boxx-app-api-blue:80"},
		{[]string{"deep.example.org"}, "dial:boxx-app-deep-blue:80"},
		{[]string{"example.com", "app.example.net"}, "dial:boxx-app-saas-blue:80"},
		{[]string{"www.example.com"}, "308:{http.request.scheme}://example.com{http.request.uri}"},
		// wildcards last, more specific first
		{[]string{"*.x.example.com"}, "dial:boxx-app-deep-blue:80"},
		{[]string{"*.example.com"}, "dial:boxx-app-saas-blue:80"},
	}
	if got := summarize(c); !reflect.DeepEqual(got, want) {
		t.Errorf("routes = %v\nwant %v", got, want)
	}

	if c.Apps.TLS == nil {
		t.Fatal("expected tls app for public wildcards")
	}
	p := c.Apps.TLS.Automation.Policies
	if len(p) != 1 || !p[0].OnDemand || !reflect.DeepEqual(p[0].Subjects, []string{"*.x.example.com", "*.example.com"}) &&
		!reflect.DeepEqual(p[0].Subjects, []string{"*.example.com", "*.x.example.com"}) {
		t.Errorf("policies = %+v", p)
	}
	ask, ok := c.Apps.HTTP.Servers["ask"]
	if !ok || ask.Listen[0] != AskAddr || len(ask.Routes) != 3 {
		t.Errorf("ask server = %+v", ask)
	}
}

func TestBuildConfigLocalHostsUseInternalCA(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"dev": {Hostname: "app.localhost", Aliases: []state.Host{{Name: "*.app.localhost"}}},
		},
	})
	if _, ok := c.Apps.HTTP.Servers["srv0"].AutomaticHTTPS["skip_certificates"]; ok {
		t.Error("local hostnames must not skip certificates: https would have none")
	}
	if c.Apps.TLS == nil {
		t.Fatal("no tls app")
	}
	if c.Apps.TLS.Automation.OnDemand != nil {
		t.Error("local wildcards must not enable on-demand TLS")
	}
	pols := c.Apps.TLS.Automation.Policies
	if len(pols) != 1 {
		t.Fatalf("policies = %+v", pols)
	}
	if !reflect.DeepEqual(pols[0].Subjects, []string{"app.localhost", "*.app.localhost"}) || pols[0].OnDemand {
		t.Errorf("policy = %+v", pols[0])
	}
	if len(pols[0].Issuers) != 1 || pols[0].Issuers[0].Module != "internal" {
		t.Errorf("issuers = %+v", pols[0].Issuers)
	}
}

func TestBuildConfigLocalAndPublicPolicies(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"dev":  {Hostname: "dev.localhost"},
			"saas": {Hostname: "example.com", Aliases: []state.Host{{Name: "*.example.com"}}},
		},
	})
	pols := c.Apps.TLS.Automation.Policies
	if len(pols) != 2 {
		t.Fatalf("policies = %+v", pols)
	}
	if !reflect.DeepEqual(pols[0].Subjects, []string{"dev.localhost"}) || pols[0].Issuers[0].Module != "internal" {
		t.Errorf("local policy = %+v", pols[0])
	}
	// example.com is left to automatic HTTPS (Let's Encrypt); only its
	// wildcard is on demand.
	if !reflect.DeepEqual(pols[1].Subjects, []string{"*.example.com"}) || !pols[1].OnDemand || len(pols[1].Issuers) != 0 {
		t.Errorf("on-demand policy = %+v", pols[1])
	}
	if c.Apps.TLS.Automation.OnDemand == nil {
		t.Error("on-demand permission missing")
	}
}

func TestBuildConfigLocalCARoot(t *testing.T) {
	s := &state.State{Singles: map[string]state.Single{"dev": {Hostname: "dev.localhost"}}}

	ca := build(t, s).Apps.PKI.CAs["local"]
	if ca.InstallTrust == nil || *ca.InstallTrust {
		t.Error("install_trust must be false")
	}
	if ca.Root != nil {
		t.Error("no root without a mounted CA: Caddy makes its own")
	}

	// The mkcert root has pathlen:0, so it must sign leaves itself: it is
	// the intermediate too.
	ca = buildWith(t, s, Options{LocalCA: true}).Apps.PKI.CAs["local"]
	want := keyPair{Certificate: "/boxx-ca/rootCA.pem", PrivateKey: "/boxx-ca/rootCA-key.pem"}
	if ca.Root == nil || *ca.Root != want {
		t.Errorf("root = %+v", ca.Root)
	}
	if ca.Intermediate == nil || *ca.Intermediate != want {
		t.Errorf("intermediate = %+v", ca.Intermediate)
	}
}

func TestBuildConfigLauncher(t *testing.T) {
	s := &state.State{Singles: map[string]state.Single{
		// a *.localhost wildcard must not swallow boxx.localhost
		"dev": {Hostname: "dev.localhost", Aliases: []state.Host{{Name: "*.localhost"}}},
	}}
	if summarize(build(t, s))[0][0].([]string)[0] == "boxx.localhost" {
		t.Fatal("launcher route without Options.Launcher")
	}

	c := buildWith(t, s, Options{Launcher: true})
	first := c.Apps.HTTP.Servers["srv0"].Routes[0]
	if !reflect.DeepEqual(first.hosts(), []string{"boxx.localhost"}) {
		t.Fatalf("first route = %v", first.hosts())
	}
	b, _ := json.Marshal(BuildConfigWith(s, Options{Launcher: true}))
	if !strings.Contains(string(b), `{"handler":"file_server","root":"/config/launcher"}`) {
		t.Errorf("no file_server for the launcher in %s", b)
	}
	subjects := c.Apps.TLS.Automation.Policies[0].Subjects
	if subjects[0] != "boxx.localhost" {
		t.Errorf("local cert subjects = %v", subjects)
	}
}

func TestBuildConfigDevAppsDialTheirPort(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"stored": {Hostname: "stored.localhost", LiveColor: "dev", Dev: &state.DevSpec{Dir: "/src/stored", Port: 3000}},
			"barded": {Hostname: "barded.localhost", LiveColor: "dev", Dev: &state.DevSpec{Dir: "/src/barded", Port: 4000}},
		},
		Groups: map[string]state.Group{
			"nurun-localhost": {Hostname: "nurun.localhost", Apps: map[string]state.GroupApp{
				"nurun": {Path: "/", LiveColor: "dev", Dev: &state.DevSpec{Port: 3000}},
				"admin": {Path: "/admin", LiveColor: "blue"},
			}},
		},
	})
	want := [][2]any{
		{[]string{"barded.localhost"}, "dial:boxx-app-barded-dev:4000"},
		{[]string{"stored.localhost"}, "dial:boxx-app-stored-dev:3000"},
		{[]string{"nurun.localhost"}, "dial:boxx-app-nurun-localhost-admin-blue:80"},
	}
	if got := summarize(c); !reflect.DeepEqual(got, want) {
		t.Errorf("routes = %v\nwant %v", got, want)
	}
	// The group's root app is the second sub-route, after /admin.
	srv := c.Apps.HTTP.Servers["srv0"]
	sub := srv.Routes[2].Handle[0].Routes[1].Handle
	if dial := sub[len(sub)-1].Upstreams[0].Dial; dial != "boxx-app-nurun-localhost-nurun-dev:3000" {
		t.Errorf("group dev app dial = %s", dial)
	}
}

func TestBuildConfigDuplicateHostGoesToFirstApp(t *testing.T) {
	c := build(t, &state.State{
		Singles: map[string]state.Single{
			"a": {Hostname: "shared.example.com"},
			"b": {Hostname: "b.example.com", Aliases: []state.Host{{Name: "shared.example.com"}}},
		},
		Groups: map[string]state.Group{
			"g": {Hostname: "shared.example.com", Apps: map[string]state.GroupApp{"web": {Path: "/"}}},
		},
	})
	want := [][2]any{
		{[]string{"shared.example.com"}, "dial:boxx-app-a-blue:80"},
		{[]string{"b.example.com"}, "dial:boxx-app-b-blue:80"},
	}
	if got := summarize(c); !reflect.DeepEqual(got, want) {
		t.Errorf("routes = %v\nwant %v", got, want)
	}
}

// With IP logging on everywhere the log settings are what they always were.
func TestBuildConfigIPLogDefault(t *testing.T) {
	s := &state.State{Singles: map[string]state.Single{"a": {Hostname: "a.com"}}}
	cfg := BuildConfig(s)
	logs := cfg["logging"].(map[string]any)["logs"].(map[string]any)
	if len(logs) != 1 || logs["access"].(map[string]any)["exclude"] != nil {
		t.Errorf("logs = %v, want only a plain access log", logs)
	}
	srv := cfg["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)["srv0"].(map[string]any)
	if got, want := srv["logs"], (map[string]any{"default_logger_name": "access"}); !reflect.DeepEqual(got, want) {
		t.Errorf("server logs = %v, want %v", got, want)
	}
}

// One hostname with it off: the rest opt in by name, and anything else goes unnamed.
func TestBuildConfigIPLogOffPerHost(t *testing.T) {
	s := &state.State{
		Singles: map[string]state.Single{
			"codes": {Hostname: "codes.com", Aliases: []state.Host{{Name: "go.us"}, {Name: "www.codes.com", Redirect: true}}, NoIPLog: []string{"codes.com", "go.us"}},
		},
		Groups: map[string]state.Group{"g": {Hostname: "g.com", Aliases: []state.Host{{Name: "*.g.com"}}}},
	}
	cfg := BuildConfig(s)
	srv := cfg["apps"].(map[string]any)["http"].(map[string]any)["servers"].(map[string]any)["srv0"].(map[string]any)
	want := map[string]any{
		"default_logger_name": "noip",
		"logger_names":        map[string]any{"www.codes.com": "access", "g.com": "access", "*.g.com": "access"},
	}
	if !reflect.DeepEqual(srv["logs"], want) {
		t.Errorf("server logs = %v, want %v", srv["logs"], want)
	}
	logs := cfg["logging"].(map[string]any)["logs"].(map[string]any)
	if got := logs["access"].(map[string]any)["exclude"]; !reflect.DeepEqual(got, []string{"http.log.access.noip"}) {
		t.Errorf("access excludes %v", got)
	}
	fields := logs["access_noip"].(map[string]any)["encoder"].(map[string]any)["fields"].(map[string]any)
	for _, f := range []string{"request>remote_ip", "request>client_ip", "request>headers", "request>uri"} {
		if fields[f] == nil {
			t.Errorf("%s isn't filtered", f)
		}
	}
}
