package devapp

import (
	"os"
	"path/filepath"
	"testing"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDetect(t *testing.T) {
	cases := []struct {
		name      string
		files     map[string]string
		image     string
		cmd       string
		wantError bool
	}{
		{
			name:  "bun lockfile",
			files: map[string]string{"package.json": `{"scripts":{"dev":"bun --hot server.ts"}}`, "bun.lock": ""},
			image: "oven/bun:1", cmd: "bun install && exec bun run dev",
		},
		{
			name:  "bun in dev script, no lockfile",
			files: map[string]string{"package.json": `{"scripts":{"dev":"PORT=4000 bun --watch src/server.ts"}}`},
			image: "oven/bun:1", cmd: "bun install && exec bun run dev",
		},
		{
			name:  "npm lockfile",
			files: map[string]string{"package.json": `{"scripts":{"dev":"node src/dev.mjs"}}`, "package-lock.json": "{}"},
			image: "node:22", cmd: "npm install && exec npm run dev",
		},
		{
			name:  "start script only",
			files: map[string]string{"package.json": `{"scripts":{"start":"node index.js"}}`},
			image: "node:22", cmd: "npm install && exec npm run start",
		},
		{
			name:      "no package.json",
			files:     map[string]string{"main.go": "package main"},
			wantError: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d, err := Detect(project(t, c.files))
			if c.wantError {
				if err == nil {
					t.Fatal("want error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if d.Image != c.image || d.Cmd != c.cmd || d.Port != DefaultPort {
				t.Fatalf("got %+v, want image %q cmd %q port %d", d, c.image, c.cmd, DefaultPort)
			}
		})
	}
}

func TestResolveDir(t *testing.T) {
	dir := t.TempDir()
	got, err := ResolveDir(dir)
	if err != nil || got != dir {
		t.Fatalf("ResolveDir(%q) = %q, %v", dir, got, err)
	}
	if _, err := ResolveDir(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("want error for missing folder")
	}
	f := filepath.Join(dir, "file")
	_ = os.WriteFile(f, nil, 0o644)
	if _, err := ResolveDir(f); err == nil {
		t.Fatal("want error for a file")
	}
	home, _ := os.UserHomeDir()
	if got, _ := ResolveDir("~"); got != home {
		t.Fatalf("ResolveDir(~) = %q, want %q", got, home)
	}
}

func TestLooksLikePath(t *testing.T) {
	for in, want := range map[string]bool{
		"~/Development/stored":    true,
		"/abs/path":               true,
		"./here":                  true,
		"..":                      true,
		"ghcr.io/acme/app:latest": false,
		"nginx":                   false,
	} {
		if got := LooksLikePath(in); got != want {
			t.Errorf("LooksLikePath(%q) = %v, want %v", in, got, want)
		}
	}
}
