// Package state owns the on-disk state for boxx.
//
// Layout:
//
//	/var/lib/boxx/state.json   — installed apps/groups/proxy info
//	/var/lib/boxx/caddy/data   — Caddy ACME storage (mounted into proxy container)
//	/var/lib/boxx/caddy/config — Caddy persisted config (mounted into proxy container)
//	/etc/boxx/                 — reserved for future operator config
//
// On macOS (where /var/lib is not writable for non-root), we fall back to
// ~/Library/Application Support/boxx so local development works without sudo.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
)

const Version = 1

// UpdateMode controls how boxx reacts to available image updates.
type UpdateMode string

const (
	UpdateModeOff    UpdateMode = "off"
	UpdateModeNotify UpdateMode = "notify"
	UpdateModeAuto   UpdateMode = "auto"
)

// Settings holds global boxx behavior knobs.
type Settings struct {
	UpdateIntervalHours int `json:"update_interval_hours,omitempty"` // default 12
	LogRetentionDays    int `json:"log_retention_days,omitempty"`    // default 30
}

// UpdatePolicy is the per-app update configuration.
type UpdatePolicy struct {
	Mode            UpdateMode `json:"mode,omitempty"`              // off|notify|auto; default notify
	LastCheck       time.Time  `json:"last_check,omitempty"`
	CurrentDigest   string     `json:"current_digest,omitempty"`    // digest of running image
	AvailableDigest string     `json:"available_digest,omitempty"` // non-empty = newer digest found
	LastStatus      string     `json:"last_status,omitempty"`       // ok|update_available|error
	LastError       string     `json:"last_error,omitempty"`
}

// EnvBackup is a one-step rollback snapshot of app env vars.
type EnvBackup struct {
	Env        map[string]string `json:"env,omitempty"`
	BackupTime time.Time         `json:"backup_time,omitempty"`
	Reason     string            `json:"reason,omitempty"` // why backup was made
}

// State is the full persisted state document.
type State struct {
	Version    int                `json:"version"`
	Settings   Settings           `json:"settings,omitempty"`
	Proxy      Proxy              `json:"proxy"`
	Singles    map[string]Single  `json:"singles"`
	Groups     map[string]Group   `json:"groups"`
	Registries []string           `json:"registries"`
}

type Proxy struct {
	Running bool   `json:"running"`
	Image   string `json:"image"`
}

// DB describes a database container provisioned by boxx.
type DB struct {
	Engine        string `json:"engine"`         // "mysql" | "postgres"
	Version       string `json:"version"`        // image tag, e.g. "8"
	Container     string `json:"container"`      // boxx-db-<slug>
	Database      string `json:"database"`       // logical db name (== app slug, sanitized)
	Username      string `json:"username"`
	Password      string `json:"password"`       // generated, used to build DATABASE_URL
	RootPassword  string `json:"root_password"`  // stored for admin ops (mysql root / postgres superuser)
}

// Host is an extra hostname an app answers to, in addition to its primary
// Hostname. Name may be a single-label wildcard ("*.example.com").
type Host struct {
	Name     string `json:"name"`
	Redirect bool   `json:"redirect,omitempty"` // 308 to the primary hostname instead of serving
}

// HostNames returns the primary hostname followed by every alias name.
func HostNames(primary string, aliases []Host) []string {
	out := make([]string, 0, 1+len(aliases))
	if primary != "" {
		out = append(out, primary)
	}
	for _, h := range aliases {
		out = append(out, h.Name)
	}
	return out
}

// Single is an app installed on its own hostname with an optional dedicated DB.
type Single struct {
	Slug         string            `json:"slug"`
	Image        string            `json:"image"`
	Hostname     string            `json:"hostname"`          // primary (canonical) hostname
	Aliases      []Host            `json:"aliases,omitempty"` // extra hostnames
	NoIPLog      []string          `json:"no_ip_log,omitempty"` // hostnames whose visitors' IPs stay out of the proxy's logs
	LiveColor    string            `json:"live_color"` // "blue" | "green" | "dev"
	Dev          *DevSpec          `json:"dev,omitempty"` // set for a dev app: runs a local folder instead of an image
	DB           *DB               `json:"db,omitempty"`
	Registry     string            `json:"registry,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	UpdatePolicy UpdatePolicy      `json:"update_policy,omitempty"`
	PrevEnv      *EnvBackup        `json:"prev_env,omitempty"`
}

// Group is a set of apps that share one hostname (and optionally one DB).
type Group struct {
	Slug     string                 `json:"slug"`
	Hostname string                 `json:"hostname"`          // primary (canonical) hostname
	Aliases  []Host                 `json:"aliases,omitempty"` // extra hostnames
	NoIPLog  []string               `json:"no_ip_log,omitempty"` // hostnames whose visitors' IPs stay out of the proxy's logs
	DB       *DB                    `json:"db,omitempty"`
	Apps     map[string]GroupApp    `json:"apps"`
}

type GroupApp struct {
	Slug         string            `json:"slug"`
	Image        string            `json:"image"`
	Path         string            `json:"path"`       // e.g. "/", "/admin"
	LiveColor    string            `json:"live_color"` // "blue" | "green" | "dev"
	Dev          *DevSpec          `json:"dev,omitempty"`  // set for a dev app: runs a local folder instead of an image
	Registry     string            `json:"registry,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	UpdatePolicy UpdatePolicy      `json:"update_policy,omitempty"`
	PrevEnv      *EnvBackup        `json:"prev_env,omitempty"`
}

// DevColor is the LiveColor of a dev app. Dev apps run one container,
// boxx-app-<slug>-dev, and are recreated in place instead of blue/green.
const DevColor = "dev"

// DevSpec describes a dev app: a project folder on the host, bind-mounted
// into a runtime image that runs the project's own dev command, so edits
// hot-reload without rebuilding an image.
type DevSpec struct {
	Dir   string `json:"dir"`   // absolute host path, mounted at /app
	Image string `json:"image"` // runtime image, e.g. "oven/bun:1"
	Cmd   string `json:"cmd"`   // shell command run in /app, e.g. "bun install && exec bun run dev"
	Port  int    `json:"port"`  // port the dev server listens on inside the container
}

// UpstreamPort is the port the proxy dials for an app: the dev server's port
// for a dev app, 80 (the boxx contract) otherwise.
func UpstreamPort(d *DevSpec) int {
	if d != nil && d.Port > 0 {
		return d.Port
	}
	return 80
}

// ---------- paths ----------

// Root returns the base directory for boxx state.
func Root() string {
	if v := os.Getenv("BOXX_HOME"); v != "" {
		return v
	}
	if runtime.GOOS == "darwin" {
		// On macOS we default to user-scoped storage; the daemon-managed
		// Linux path requires root and isn't usable for local dev.
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Application Support", "boxx")
		}
	}
	return "/var/lib/boxx"
}

// StateFile is the path to the JSON state document.
func StateFile() string { return filepath.Join(Root(), "state.json") }

// CaddyDataDir is mounted into the proxy container as ACME storage.
func CaddyDataDir() string { return filepath.Join(Root(), "caddy", "data") }

// CaddyConfigDir is mounted into the proxy container for persisted config.
func CaddyConfigDir() string { return filepath.Join(Root(), "caddy", "config") }

// EnsureDirs creates all required directories with safe permissions.
func EnsureDirs() error {
	for _, d := range []string{Root(), CaddyDataDir(), CaddyConfigDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return nil
}

// ---------- load / save ----------

var saveMu sync.Mutex

// Load reads the state file. A missing file returns a zero-valued, ready-to-use State.
func Load() (*State, error) {
	if err := EnsureDirs(); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(StateFile())
	if errors.Is(err, os.ErrNotExist) {
		return newDefault(), nil
	}
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("parse state.json: %w", err)
	}
	if s.Version == 0 {
		s.Version = Version
	}
	if s.Singles == nil {
		s.Singles = map[string]Single{}
	}
	if s.Groups == nil {
		s.Groups = map[string]Group{}
	}
	// Populate settings defaults for state files that predate this field.
	if s.Settings.UpdateIntervalHours == 0 {
		s.Settings.UpdateIntervalHours = 12
	}
	if s.Settings.LogRetentionDays == 0 {
		s.Settings.LogRetentionDays = 30
	}
	return &s, nil
}

func newDefault() *State {
	return &State{
		Version: Version,
		Proxy:   Proxy{Running: false, Image: "caddy:2"},
		Singles: map[string]Single{},
		Groups:  map[string]Group{},
		Settings: Settings{
			UpdateIntervalHours: 12,
			LogRetentionDays:    30,
		},
	}
}

// Save atomically writes the state file under an exclusive flock.
func Save(s *State) error {
	saveMu.Lock()
	defer saveMu.Unlock()

	if err := EnsureDirs(); err != nil {
		return err
	}
	lockPath := filepath.Join(Root(), ".state.lock")
	lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open lock: %w", err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("flock: %w", err)
	}
	defer syscall.Flock(int(lf.Fd()), syscall.LOCK_UN)

	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := StateFile() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, StateFile())
}
