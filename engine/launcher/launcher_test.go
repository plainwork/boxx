package launcher

import (
	"strings"
	"testing"

	"github.com/plainwork/boxx/engine/state"
)

func testState() *state.State {
	return &state.State{
		Singles: map[string]state.Single{
			"cover-calc": {Hostname: "covers.localhost", LiveColor: "dev",
				Dev: &state.DevSpec{Dir: "/src/cover-calc", Cmd: "bun install && exec bun run dev", Port: 3000}},
			"site": {Hostname: "example.com", Image: "ghcr.io/acme/site:latest",
				Aliases: []state.Host{{Name: "www.example.com", Redirect: true}, {Name: "*.example.com"}}},
		},
		Groups: map[string]state.Group{
			"nurun-localhost": {Hostname: "nurun.localhost", DB: &state.DB{Engine: "mysql", Version: "8.0"},
				Apps: map[string]state.GroupApp{
					"nurun": {Path: "/", Dev: &state.DevSpec{Dir: "/src/nurun", Port: 3000}},
					"admin": {Path: "/admin", Dev: &state.DevSpec{Dir: "/src/nurun-admin", Port: 3000}},
				}},
		},
	}
}

func TestBuild(t *testing.T) {
	p := Build(testState())
	var hosts []string
	for _, st := range p.Sites {
		hosts = append(hosts, st.Host)
	}
	// local sites first, then by hostname
	if got := strings.Join(hosts, " "); got != "covers.localhost nurun.localhost example.com" {
		t.Fatalf("site order = %s", got)
	}
	if p.Local != 2 || p.Dev != 3 {
		t.Errorf("local = %d, dev = %d", p.Local, p.Dev)
	}
	g := p.Sites[1]
	if g.DB != "mysql:8.0" || len(g.Apps) != 2 {
		t.Fatalf("group = %+v", g)
	}
	if g.Apps[0].Path != "/" || g.Apps[0].URL != "https://nurun.localhost/" ||
		g.Apps[1].Path != "/admin" || g.Apps[1].URL != "https://nurun.localhost/admin/" || g.Apps[1].Ref != "nurun-localhost/admin" {
		t.Errorf("group apps = %+v", g.Apps)
	}
	site := p.Sites[2]
	if len(site.Also) != 2 || site.Also[0].URL != "https://www.example.com/" || !site.Also[0].Redirect || site.Also[1].URL != "" {
		t.Errorf("aliases = %+v", site.Also)
	}
	if !strings.Contains(p.Sites[0].Search, "/src/cover-calc") {
		t.Errorf("search text = %q", p.Sites[0].Search)
	}
}

func TestRender(t *testing.T) {
	s := testState()
	a := s.Singles["cover-calc"]
	a.Dev.Cmd = `echo "<script>alert(1)</script>"`
	s.Singles["cover-calc"] = a
	b, err := Render(s)
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		`href="https://covers.localhost/"`,
		`href="https://nurun.localhost/admin/"`,
		"/src/nurun-admin",
		"mysql:8.0",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if strings.Contains(html, "<script>alert(1)") {
		t.Error("dev command is not escaped")
	}
}

func TestRenderEmpty(t *testing.T) {
	b, err := Render(&state.State{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "No apps yet") {
		t.Error("empty page has no hint")
	}
}
