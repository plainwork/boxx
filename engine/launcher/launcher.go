// Package launcher renders the boxx launcher: a page at https://boxx.localhost
// that lists every installed app with its links, so local projects are one
// click (or a few keystrokes) away. boxx rewrites it whenever the apps
// change, and the proxy serves it as a static file; nothing else runs.
package launcher

import (
	"bytes"
	_ "embed"
	"html/template"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/state"
)

// Hostname is where the launcher is served. Apps can't use it.
const Hostname = "boxx.localhost"

// Dir is the launcher's folder on the host. It sits in the Caddy config
// folder, which the proxy already mounts at /config.
func Dir() string { return filepath.Join(state.CaddyConfigDir(), "launcher") }

// ProxyDir is Dir as the proxy container sees it.
const ProxyDir = "/config/launcher"

// Enabled reports whether this machine gets a launcher: a Mac, which boxx
// treats as a dev machine, or any host with an app on a local hostname.
func Enabled(s *state.State) bool {
	if runtime.GOOS == "darwin" {
		return true
	}
	for _, a := range s.Singles {
		if a.Dev != nil || anyLocal(a.Hostname, a.Aliases) {
			return true
		}
	}
	for _, g := range s.Groups {
		if anyLocal(g.Hostname, g.Aliases) {
			return true
		}
	}
	return false
}

func anyLocal(primary string, aliases []state.Host) bool {
	for _, h := range state.HostNames(primary, aliases) {
		if hostnames.IsLocal(h) {
			return true
		}
	}
	return false
}

//go:embed page.html
var pageHTML string

var page = template.Must(template.New("launcher").Parse(pageHTML))

// Site is one card on the page: a single app, or a group and its apps.
type Site struct {
	Name    string // app or group slug
	Host    string // primary hostname
	URL     string
	Group   bool
	Also    []Alias
	DB      string // "mysql:8.0", or ""
	Apps    []App
	Search  string // lowercased text the filter matches against
	IsLocal bool
}

// Alias is an extra hostname. Wildcards get no link.
type Alias struct {
	Name     string
	URL      string
	Redirect bool
}

// App is one app: the single app of a site, or one app of a group.
type App struct {
	Name   string
	Ref    string // what boxx commands take: "slug" or "group/app"
	Path   string // "/" for a single app
	URL    string
	Dev    bool
	Folder string // dev app folder, shortened to ~/…
	Cmd    string
	Port   int
	Image  string // image app
}

// Page is the template's data.
type Page struct {
	Machine string
	Updated time.Time
	Sites   []Site
	Local   int // how many sites are on local hostnames
	Dev     int // how many dev apps
}

// Build turns boxx state into the page's data, sites sorted by hostname with
// local ones first.
func Build(s *state.State) Page {
	p := Page{Updated: time.Now()}
	p.Machine, _ = os.Hostname()
	p.Machine = strings.TrimSuffix(p.Machine, ".local")

	for _, slug := range sortedKeys(s.Singles) {
		a := s.Singles[slug]
		app := App{Name: slug, Ref: slug, Path: "/", URL: siteURL(a.Hostname), Image: a.Image}
		devInfo(&app, a.Dev)
		p.Sites = append(p.Sites, site(slug, a.Hostname, a.Aliases, a.DB, false, []App{app}))
	}
	for _, gslug := range sortedKeys(s.Groups) {
		g := s.Groups[gslug]
		apps := []App{}
		for _, aslug := range sortedKeys(g.Apps) {
			a := g.Apps[aslug]
			path := "/" + strings.Trim(a.Path, "/")
			url := siteURL(g.Hostname)
			if path != "/" {
				url += strings.TrimPrefix(path, "/") + "/"
			}
			app := App{Name: aslug, Ref: gslug + "/" + aslug, Path: path, URL: url, Image: a.Image}
			devInfo(&app, a.Dev)
			apps = append(apps, app)
		}
		sort.SliceStable(apps, func(i, j int) bool { return apps[i].Path < apps[j].Path })
		p.Sites = append(p.Sites, site(gslug, g.Hostname, g.Aliases, g.DB, true, apps))
	}

	sort.SliceStable(p.Sites, func(i, j int) bool {
		if p.Sites[i].IsLocal != p.Sites[j].IsLocal {
			return p.Sites[i].IsLocal
		}
		return p.Sites[i].Host < p.Sites[j].Host
	})
	for _, st := range p.Sites {
		if st.IsLocal {
			p.Local++
		}
		for _, a := range st.Apps {
			if a.Dev {
				p.Dev++
			}
		}
	}
	return p
}

func site(name, host string, aliases []state.Host, db *state.DB, group bool, apps []App) Site {
	st := Site{Name: name, Host: host, URL: siteURL(host), Group: group, Apps: apps, IsLocal: hostnames.IsLocal(host)}
	if db != nil {
		st.DB = db.Engine + ":" + db.Version
	}
	words := []string{name, host}
	for _, h := range aliases {
		al := Alias{Name: h.Name, Redirect: h.Redirect}
		if !strings.HasPrefix(h.Name, "*.") {
			al.URL = siteURL(h.Name)
		}
		st.Also = append(st.Also, al)
		words = append(words, h.Name)
	}
	for _, a := range apps {
		words = append(words, a.Name, a.Path, a.Folder, a.Image)
	}
	st.Search = strings.ToLower(strings.Join(words, " "))
	return st
}

func devInfo(app *App, d *state.DevSpec) {
	if d == nil {
		return
	}
	app.Dev = true
	app.Folder = tildePath(d.Dir)
	app.Cmd = d.Cmd
	app.Port = state.UpstreamPort(d)
}

func siteURL(host string) string { return "https://" + host + "/" }

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(p, home+"/") {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Render returns the launcher page for s.
func Render(s *state.State) ([]byte, error) {
	var b bytes.Buffer
	if err := page.Execute(&b, Build(s)); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Write renders the page into Dir, replacing it atomically.
func Write(s *state.State) error {
	b, err := Render(s)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(Dir(), ".index.html.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(Dir(), "index.html"))
}
