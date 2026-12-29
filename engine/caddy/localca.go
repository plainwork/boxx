package caddy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/plainwork/boxx/engine/dockerx"
)

// LocalCAMount is where the proxy container sees the local CA root.
const LocalCAMount = "/boxx-ca"

// Labels on the proxy container record how it was started, so Ensure can tell
// when it needs recreating to pick up a CA or a different bind address.
const (
	labelCA   = "boxx.proxy.ca"   // host CA directory mounted at LocalCAMount; "" for none
	labelBind = "boxx.proxy.bind" // host address 80/443 are published on
)

// LocalCADir finds the mkcert CA root on this machine: $CAROOT, then
// `mkcert -CAROOT`, then mkcert's default location. It returns "" unless both
// rootCA.pem and rootCA-key.pem are there.
func LocalCADir() string {
	candidates := []string{os.Getenv("CAROOT")}
	if out, err := exec.Command("mkcert", "-CAROOT").Output(); err == nil {
		candidates = append(candidates, strings.TrimSpace(string(out)))
	}
	if home, err := os.UserHomeDir(); err == nil {
		if runtime.GOOS == "darwin" {
			candidates = append(candidates, filepath.Join(home, "Library", "Application Support", "mkcert"))
		} else {
			candidates = append(candidates, filepath.Join(home, ".local", "share", "mkcert"))
		}
	}
	for _, dir := range candidates {
		if dir != "" && isFile(filepath.Join(dir, "rootCA.pem")) && isFile(filepath.Join(dir, "rootCA-key.pem")) {
			return dir
		}
	}
	return ""
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// BindAddr is the host address the proxy publishes 80 and 443 on. A Mac is a
// dev machine, so its apps stay on loopback; a server listens everywhere.
func BindAddr() string {
	if runtime.GOOS == "darwin" {
		return "127.0.0.1"
	}
	return "0.0.0.0"
}

// ProxyCADir returns the CA directory the running proxy has mounted, or "".
func ProxyCADir(ctx context.Context) string {
	return dockerx.Label(ctx, ProxyContainer, labelCA)
}

func proxyHasLocalCA(ctx context.Context) bool { return ProxyCADir(ctx) != "" }

// proxyCurrent reports whether the running proxy matches the CA dir and bind
// address it would be started with now. A proxy from before these labels
// existed was started on 0.0.0.0 without a CA.
func proxyCurrent(ctx context.Context, caDir, bind string) bool {
	gotBind := dockerx.Label(ctx, ProxyContainer, labelBind)
	if gotBind == "" {
		gotBind = "0.0.0.0"
	}
	return ProxyCADir(ctx) == caDir && gotBind == bind
}
