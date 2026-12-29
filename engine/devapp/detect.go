// Package devapp works out how to run a project folder as a boxx dev app:
// which runtime image, which dev command and which port, from the files
// the project already has.
package devapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// DefaultPort is the port boxx gives a dev server through $PORT. Every dev app
// runs in its own container, so they can all use the same one.
const DefaultPort = 3000

// Defaults is what Detect suggests for a project; every field can be overridden.
type Defaults struct {
	Image   string // runtime image
	Cmd     string // dev command, run with sh -c in /app
	Port    int    // port the dev server listens on in the container
	Runtime string // "bun" | "node", for display
}

// ResolveDir expands ~ and makes dir absolute, and checks it is a directory.
func ResolveDir(dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "", errors.New("folder is required")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("folder %s: %w", abs, err)
	}
	if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a folder", abs)
	}
	return abs, nil
}

// LooksLikePath reports whether s was typed as a folder path rather than an
// image reference: it starts with /, ~ or a dot.
func LooksLikePath(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, ".")
}

// Detect suggests how to run the project in dir.
//
//   - bun.lock / bun.lockb, or a dev script that calls bun → oven/bun:1
//   - any other package.json → node:22 with npm
//
// The command installs dependencies (into the node_modules volume) and then
// execs the project's own "dev" script, falling back to "start".
func Detect(dir string) (Defaults, error) {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Defaults{}, fmt.Errorf("no package.json in %s: pass --cmd and --dev-image to run it", dir)
		}
		return Defaults{}, err
	}
	if err := json.Unmarshal(b, &pkg); err != nil {
		return Defaults{}, fmt.Errorf("package.json: %w", err)
	}
	script := "dev"
	if _, ok := pkg.Scripts["dev"]; !ok {
		if _, ok := pkg.Scripts["start"]; ok {
			script = "start"
		}
	}

	bun := exists(dir, "bun.lock") || exists(dir, "bun.lockb") ||
		strings.Contains(pkg.Scripts[script], "bun ")
	if bun {
		return Defaults{
			Image:   "oven/bun:1",
			Cmd:     "bun install && exec bun run " + script,
			Port:    DefaultPort,
			Runtime: "bun",
		}, nil
	}
	// npm install, not npm ci: ci deletes node_modules and reinstalls all of
	// it, and a dev app's container restarts often. install only fetches
	// what changed, like a local `npm install` would.
	return Defaults{
		Image:   "node:22",
		Cmd:     "npm install && exec npm run " + script,
		Port:    DefaultPort,
		Runtime: "node",
	}, nil
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}
