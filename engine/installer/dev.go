package installer

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/plainwork/boxx/engine/caddy"
	"github.com/plainwork/boxx/engine/db"
	"github.com/plainwork/boxx/engine/devapp"
	"github.com/plainwork/boxx/engine/dockerx"
	"github.com/plainwork/boxx/engine/hostnames"
	"github.com/plainwork/boxx/engine/state"
	"github.com/plainwork/boxx/engine/util"
)

// AppColors are every container color an app can run as. Blue and green are
// the two halves of an image app's deploy; dev is a dev app's only container.
var AppColors = []string{"blue", "green", state.DevColor}

// DevModulesVolume holds a dev app's node_modules, so the container gets
// Linux builds of native packages and the host's node_modules is untouched.
func DevModulesVolume(containerSlug string) string {
	return "boxx_dev_modules_" + containerSlug
}

// DevSlug is the slug a dev app gets from its folder name.
func DevSlug(dir string) string { return util.Slugify(filepath.Base(dir)) }

// DevHostname is the default hostname for a dev app: <slug>.localhost, which
// browsers resolve to this machine without any DNS setup.
func DevHostname(slug string) string { return slug + ".localhost" }

// PrepareDev fills in a dev spec's defaults from its folder and checks it.
// Dir must be set; Image, Cmd and Port are detected when empty.
func PrepareDev(d *state.DevSpec) error {
	dir, err := devapp.ResolveDir(d.Dir)
	if err != nil {
		return err
	}
	d.Dir = dir
	if d.Image == "" || d.Cmd == "" {
		def, err := devapp.Detect(dir)
		if err != nil {
			return err
		}
		if d.Image == "" {
			d.Image = def.Image
		}
		if d.Cmd == "" {
			d.Cmd = def.Cmd
		}
	}
	if d.Port == 0 {
		d.Port = devapp.DefaultPort
	}
	if d.Port < 1 || d.Port > 65535 {
		return fmt.Errorf("port %d is out of range", d.Port)
	}
	return nil
}

// devEnv is a dev container's environment. Later entries win in docker run,
// so the app's own env can override NODE_ENV, and the boxx-managed keys win
// over everything. Bun and dotenv don't override variables that are already
// set, so these also win over the project's .env file.
func devEnv(stored map[string]string, dbRec *state.DB, path string, port int) []string {
	env := []string{"NODE_ENV=development"}
	for k, v := range stored {
		env = append(env, k+"="+v)
	}
	if dbRec != nil {
		env = append(env, "DATABASE_URL="+db.URL(dbRec))
	}
	if path != "" && path != "/" {
		env = append(env, "BASE_PATH="+strings.TrimRight(path, "/"))
	}
	return append(env, fmt.Sprintf("PORT=%d", port))
}

// startDev (re)creates a dev app's container: the project folder at /app,
// node_modules in its own volume, running the dev command. It replaces any
// container already there, so it is both install and redeploy.
func startDev(ctx context.Context, containerSlug string, d *state.DevSpec, env []string, progress Progress) (string, error) {
	if !dockerx.ImageExists(ctx, d.Image) {
		progress("pull", "docker pull "+d.Image)
		if err := dockerx.Pull(ctx, d.Image); err != nil {
			return "", err
		}
	}
	container := caddyContainerName(containerSlug, state.DevColor)
	if err := dockerx.Rm(ctx, container); err != nil {
		return "", err
	}
	progress("app", "starting "+container+" from "+d.Dir)
	err := dockerx.Run(ctx, dockerx.RunOpts{
		Name:    container,
		Image:   d.Image,
		Network: caddy.Network,
		Restart: "unless-stopped",
		Env:     env,
		Workdir: "/app",
		// Hold stdin open like a terminal does. Some watchers quit when
		// stdin closes: `tailwindcss --watch` exits after its first build.
		Stdin: true,
		Volumes: map[string]string{
			d.Dir:                           "/app",
			DevModulesVolume(containerSlug): "/app/node_modules",
			"boxx_storage_" + containerSlug: "/storage",
		},
		Labels: map[string]string{"boxx.dev.dir": d.Dir},
		Cmd:    []string{"sh", "-c", d.Cmd},
	})
	return container, err
}

// waitDevServer waits for the dev server to answer HTTP on its port. Any
// response counts, since a dev app needn't serve /up. It never fails the
// operation: it returns a warning to show, or "" when the server answered.
func waitDevServer(ctx context.Context, container string, port int, max time.Duration, progress Progress) string {
	progress("up", fmt.Sprintf("waiting for the dev server on :%d", port))
	probe := mkProbe("curlimages/curl:latest", []string{
		"-sS", "-o", "/dev/null", "-m", "3", fmt.Sprintf("http://%s:%d/", container, port),
	})
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if probeOK(ctx, probe) {
			return ""
		}
		select {
		case <-ctx.Done():
			return ctx.Err().Error()
		case <-time.After(2 * time.Second):
		}
	}
	logs, _ := dockerx.LogsTail(ctx, container, 20)
	return fmt.Sprintf("the dev server isn't answering on :%d yet (still installing? wrong --port?)\n--- last logs ---\n%s", port, logs)
}

// devWaitTime is how long an install or redeploy waits for a dev server. The
// first start runs a full dependency install, so it gets longer.
const devWaitTime = 90 * time.Second

// Reinstall drops a dev app's node_modules volume and recreates its container,
// so dependencies are installed from scratch. Use it after changing them.
func Reinstall(ctx context.Context, slugRef string, progress Progress) error {
	if progress == nil {
		progress = noop
	}
	s, err := state.Load()
	if err != nil {
		return err
	}
	t, err := resolveTarget(s, slugRef)
	if err != nil {
		return err
	}
	if t.dev() == nil {
		return fmt.Errorf("%s is not a dev app; reinstall only applies to dev apps", slugRef)
	}
	container := caddyContainerName(t.containerSlug(), state.DevColor)
	progress("app", "removing "+container)
	if err := dockerx.Rm(ctx, container); err != nil {
		return err
	}
	progress("deps", "removing node_modules volume")
	if err := dockerx.RmVolume(ctx, DevModulesVolume(t.containerSlug())); err != nil {
		return err
	}
	return redeployDev(ctx, t, progress)
}

// redeployDev recreates a dev app's container with its current env.
func redeployDev(ctx context.Context, t *deployTarget, progress Progress) error {
	d := t.dev()
	if d == nil {
		return errors.New("not a dev app")
	}
	env := devEnv(t.storedEnv(), t.db(), t.path(), d.Port)
	container, err := startDev(ctx, t.containerSlug(), d, env, progress)
	if err != nil {
		return err
	}
	if warn := waitDevServer(ctx, container, d.Port, devWaitTime, progress); warn != "" {
		progress("warn", warn)
	}
	progress("done", "recreated "+container)
	return nil
}

// installDevSingle installs a dev app on its own hostname. Unlike an image
// install it doesn't gate on /up or roll back when the dev server is slow or
// broken: the container keeps running and you fix the code it is watching.
func installDevSingle(ctx context.Context, spec SingleSpec, progress Progress) (*state.Single, error) {
	if err := PrepareDev(spec.Dev); err != nil {
		return nil, err
	}
	slug := spec.Slug
	if slug == "" {
		slug = DevSlug(spec.Dev.Dir)
	}
	if spec.Hostname == "" {
		spec.Hostname = DevHostname(slug)
	}

	s, err := state.Load()
	if err != nil {
		return nil, err
	}
	if _, exists := s.Singles[slug]; exists {
		return nil, fmt.Errorf("an app with slug %q is already installed (use --slug to pick another)", slug)
	}
	spec.Hostname, spec.Aliases, err = PrepareHosts(s, spec.Hostname, spec.Aliases, hostnames.Owner{Slug: slug})
	if err != nil {
		return nil, err
	}

	progress("proxy", "ensuring boxx-proxy is running")
	if err := caddy.Ensure(ctx, s.Proxy.Image); err != nil {
		return nil, fmt.Errorf("proxy: %w", err)
	}

	var dbRec *state.DB
	if spec.DBEngine != "" {
		progress("db", "provisioning "+spec.DBEngine+" container")
		dbRec, err = db.Provision(ctx, slug, spec.DBEngine, "", nil)
		if err != nil {
			return nil, fmt.Errorf("db: %w", err)
		}
	}
	rollback := func(container string) {
		_ = dockerx.Rm(ctx, container)
		if dbRec != nil {
			_ = dockerx.Rm(ctx, dbRec.Container)
			_ = dockerx.RmVolume(ctx, "boxx_db_"+slug)
		}
	}

	container, err := startDev(ctx, slug, spec.Dev, devEnv(spec.Env, dbRec, "/", spec.Dev.Port), progress)
	if err != nil {
		rollback(caddyContainerName(slug, state.DevColor))
		return nil, err
	}

	app := state.Single{
		Slug:         slug,
		Hostname:     spec.Hostname,
		Aliases:      spec.Aliases,
		LiveColor:    state.DevColor,
		Dev:          spec.Dev,
		DB:           dbRec,
		Env:          spec.Env,
		UpdatePolicy: state.UpdatePolicy{Mode: state.UpdateModeOff},
	}
	s.Singles[slug] = app
	progress("caddy", "applying new route for "+spec.Hostname)
	if err := caddy.Apply(ctx, s); err != nil {
		rollback(container)
		delete(s.Singles, slug)
		return nil, fmt.Errorf("caddy apply: %w", err)
	}
	if err := state.Save(s); err != nil {
		return nil, err
	}

	if warn := waitDevServer(ctx, container, spec.Dev.Port, devWaitTime, progress); warn != "" {
		progress("warn", warn)
	}
	progress("done", "installed "+slug+" → https://"+spec.Hostname)
	return &app, nil
}
