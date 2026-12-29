# boxx

A tiny TUI + CLI for installing and orchestrating dockerized apps on a single Linux host,
and for running your projects locally on a Mac with hot reload at `https://<name>.localhost`.
[boxxup.com](https://boxxup.com)

> **A personal project.** boxx works, and I run my own production sites on it, but it's
> built for how I work, not as a supported product. It isn't meant for critical production
> apps. If you use it, you're on your own: read the code, test it on your setup and keep backups.

## Install

```sh
curl https://get.boxxup.com | sh
```

get.boxxup.com serves [`install.sh`](install.sh) from this repo. On Linux it also installs
Docker (if missing), enables it as a systemd service so it starts on reboot, and adds your
user to the `docker` group. Env vars pin a release or skip Docker (`PREFIX` changes
where boxx goes; see the top of `install.sh`):

```sh
curl https://get.boxxup.com | VERSION=v0.3.2 sh
curl https://get.boxxup.com | SKIP_DOCKER=1 sh
```

After the script finishes, run:

```sh
boxx install <image> --host <hostname>   # deploy your first app
boxx upgrade                             # upgrade boxx to the latest release
boxx                                     # open the TUI
```

## The contract

An image works with boxx if it:

1. Is a Docker image (public or private registry)
2. Listens HTTP on port 80
3. Exposes `GET /up` returning 2xx
4. Persists data under `/storage`
5. Reads its DB connection from `DATABASE_URL` (when a DB is requested)

## Hostnames

Every app has one primary hostname and any number of extra ones. Each hostname
gets its own Let's Encrypt certificate; point its DNS at the server first.

```sh
# serve on several hostnames; the first --host is the primary
boxx install <image> --host example.com --host app.example.net

# www.example.com 308-redirects to example.com (path and query kept)
boxx install <image> --host example.com --redirect-host www.example.com

# change them later (or use "hostnames" in the TUI app menu)
boxx host ls <app>
boxx host add <app> www.example.com --redirect
boxx host rm <app> app.example.net
boxx host primary <app> www.example.com
boxx host redirect <app> www.example.com --off
```

For groups, use the group slug: hostnames belong to the whole group.

A hostname can belong to only one app; boxx refuses duplicates, and
`boxx doctor` reports any left over from older versions.

**Subdomains into one app.** Add a wildcard and read the `Host` header in your
app to tell tenants apart:

```sh
boxx host add <app> '*.example.com'
```

- Create a wildcard DNS record (`*.example.com` → server IP).
- `*` matches exactly one label: `a.example.com`, not `example.com` or `a.b.example.com`.
- Each subdomain gets its own certificate on its first HTTPS visit, which takes a
  few seconds. Only subdomains matching one of your wildcards are issued.
- Let's Encrypt allows about 50 new certificates per week per registered domain.
- An exact hostname on another app (e.g. `api.example.com`) wins over the wildcard.
- Needs Caddy v2.8+ in the proxy; `boxx doctor` checks this.

**IP addresses in the logs.** The proxy logs every request, visitor's IP included. Turn
that off per hostname (or press `i` on it under "hostnames" in the TUI):

```sh
boxx host ip-log <app> --off                 # every hostname of the app
boxx host ip-log <app> go.example.com --off  # just one; without --off it's back on
```

Off also leaves out the request headers and anything after the `?` in the address. The
time, hostname, path, status and size stay, so visit counts still work. `boxx host ls`
shows each hostname's setting. New hostnames start with it on, and lines already logged
aren't changed: the command prints how to delete them.

## Groups

A group puts several apps behind one hostname, each on its own path prefix:

```sh
boxx install-group --host example.com --db postgres \
  --app ghcr.io/acme/site:latest=/ \
  --app ghcr.io/acme/admin:latest=/admin

# add apps to the group later (or "app in a group" under n in the TUI)
boxx group add example-com --app ghcr.io/acme/docs:latest=/docs
```

- The longest prefix wins, so `/admin` is matched before `/`.
- The proxy strips the prefix: the app at `/admin` sees `/` and serves its own
  `GET /up`. boxx sets `BASE_PATH=/admin` so it can build its links.
- `--db` gives the group one database; every app gets the same `DATABASE_URL`,
  including apps added later. Each app has its own `/storage` volume.
- The group slug comes from the hostname (`example.com` → `example-com`), an
  app's slug from its path, or from its image for `/`.
- `boxx group add` refuses a path or slug the group already has; the apps
  already running aren't touched.
- Hostname commands take the group slug. `deploy`, `logs` and `remove` take
  `<group>/<app>`; `boxx remove <group>` removes every app and the database.

## Local development (macOS)

boxx can also run the projects you'd normally start with `bun run dev`, so they're always
up at a stable `https://<name>.localhost` instead of a port you have to remember:

```sh
boxx install --dev ~/Development/stored --db mysql          # https://stored.localhost
boxx install --dev ~/Development/cover-calc --host covers.localhost
boxx install --dev ~/Development/barded --port 4000         # a server with a fixed port

# a group: nurun at /, nurun-admin at /admin, one shared database
boxx install-group --host nurun.localhost --db mysql \
  --dev ~/Development/nurun=/ --dev ~/Development/nurun-admin=/admin
```

In the TUI, type a folder (`~/…`, `/…`, `./…`) where it asks for an image.

**https://boxx.localhost** is a launcher: every app with its links, folder and database,
filterable from the keyboard (type, `↑ ↓`, `enter`). boxx rewrites it whenever apps change
and the proxy serves it, so nothing extra runs. It's on for a Mac, or any host with an app
on a local hostname, and no app can claim that hostname.

- **Hot reload.** The folder is mounted into a runtime container (`oven/bun:1`, or `node:22`
  for npm projects) that runs the project's own dev script, so `bun --watch`, `--hot`,
  `tailwindcss --watch` and live-reload sockets all see your saves. Nothing is rebuilt.
- **One port, no clashes.** Every dev app has its own container, so they can all listen on
  `$PORT` (3000). `--port` is for servers that ignore `$PORT`.
- **HTTPS that's already trusted.** With [mkcert](https://github.com/FiloSottile/mkcert)
  installed (`brew install mkcert && mkcert -install`), its root signs every local
  certificate. Without it, `boxx doctor` shows how to trust Caddy's own root instead.
- **No DNS setup.** `*.localhost` resolves to this machine. Other local names (`.test`,
  `.local`) work too but need an `/etc/hosts` entry; `boxx doctor` prints it.
- **Always on.** Dev apps restart with Docker Desktop. The proxy listens on 127.0.0.1 only.
- **Env.** The project's `.env` is still read. `DATABASE_URL`, `PORT`, `BASE_PATH` and
  anything set with `boxx config set` win over it. `NODE_ENV` is `development`.
- **Dependencies** live in a volume, so the container gets Linux builds and your own
  `node_modules` stays as it is. After changing dependencies run `boxx reinstall <app>`.
- `boxx deploy <app>` recreates a dev app's container (e.g. after `boxx config set`), and
  `boxx remove <app>` removes it without touching the folder.
- Live-reload clients must connect with `wss://` on an https page:
  `(location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + …`.

## Upgrading

See [docs/upgrading.md](docs/upgrading.md).

## Dev

```sh
make build
./boxx doctor   # check the host
./boxx          # launch the TUI
make release VERSION=v0.1.0   # tag and push to trigger a GitHub release
```
