package devapp

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestCompletePath(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"nurun", "nurun-admin", "cover-calc", "Stored", ".hidden"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(root, "notes.txt"), nil, 0o644)
	_ = os.WriteFile(filepath.Join(root, "nurun.code-workspace"), nil, 0o644)
	if err := os.Symlink(filepath.Join(root, "cover-calc"), filepath.Join(root, "covers")); err != nil {
		t.Fatal(err)
	}
	r := root + "/"

	cases := []struct {
		in    string
		out   string
		names []string
	}{
		{r + "cov", r + "cover", []string{"cover-calc", "covers"}}, // symlinked folder counts
		{r + "cover-", r + "cover-calc/", nil},                     // unique: finish + slash
		{r + "nu", r + "nurun", []string{"nurun", "nurun-admin"}},  // files are skipped
		{r + "st", r + "Stored/", nil},                             // case-insensitive
		{r + "no", r + "no", nil},                                  // only a file matches
		{r + ".h", r + ".hidden/", nil},                            // hidden on request
		{r + "x", r + "x", nil},                                    // nothing
		{root + "/missing/x", root + "/missing/x", nil},            // no such folder
		{"ghcr.io/acme/app", "ghcr.io/acme/app", nil},              // an image: untouched
	}
	for _, c := range cases {
		out, names := CompletePath(c.in)
		if out != c.out || !reflect.DeepEqual(names, c.names) {
			t.Errorf("CompletePath(%q) = %q %v, want %q %v", c.in, out, names, c.out, c.names)
		}
	}

	// Everything in a folder, hidden ones left out.
	_, names := CompletePath(r)
	if !reflect.DeepEqual(names, []string{"cover-calc", "covers", "nurun", "nurun-admin", "Stored"}) {
		t.Errorf("listing = %v", names)
	}
}

func TestCompletePathHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "Development", "stored"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, _ := CompletePath("~"); out != "~/" {
		t.Errorf("~ → %q", out)
	}
	if out, _ := CompletePath("~/Dev"); out != "~/Development/" {
		t.Errorf("~/Dev → %q", out)
	}
	if out, _ := CompletePath("~/Development/st"); out != "~/Development/stored/" {
		t.Errorf("~/Development/st → %q", out)
	}
}
