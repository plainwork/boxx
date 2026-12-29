package installer

import (
	"reflect"
	"testing"

	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/state"
)

func TestChangeIPLog(t *testing.T) {
	s := &state.State{
		Singles: map[string]state.Single{"app": {Hostname: "a.com", Aliases: []state.Host{{Name: "b.com"}, {Name: "*.c.com"}}}},
		Groups:  map[string]state.Group{"grp": {Hostname: "g.com"}},
	}
	app, grp := hostnames.Owner{Slug: "app"}, hostnames.Owner{Group: true, Slug: "grp"}
	step := func(o hostnames.Owner, names []string, on bool, want ...string) {
		t.Helper()
		if err := changeIPLog(s, o, names, on); err != nil {
			t.Fatal(err)
		}
		if got := noIPLog(s, o); len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("off = %v, want %v", got, want)
		}
	}
	step(app, []string{"B.com"}, false, "b.com")
	step(app, []string{"b.com"}, false, "b.com") // twice is once
	step(app, nil, false, "a.com", "b.com", "*.c.com")
	step(app, []string{"a.com"}, true, "b.com", "*.c.com")
	step(grp, nil, false, "g.com")
	if err := changeIPLog(s, app, []string{"other.com"}, false); err == nil {
		t.Error("a hostname the app doesn't have was accepted")
	}

	// Changing the primary keeps each name's setting; a removed name loses it.
	setHosts(s, app, "b.com", []state.Host{{Name: "a.com"}})
	setNoIPLog(s, app, noIPLog(s, app))
	if got := noIPLog(s, app); !reflect.DeepEqual(got, []string{"b.com"}) {
		t.Errorf("after host changes off = %v, want [b.com]", got)
	}
}
