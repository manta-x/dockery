package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"api/internal/biz"
	"api/internal/conf"
	"api/internal/embeddedregistry"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/types/known/durationpb"
)

const defaultListen = "127.0.0.1:2050"

type runtimePaths struct {
	root, config, metadata, blobs string
}

type bootstrapPasswordFile string

func resolvePaths(override string) (runtimePaths, error) {
	if override == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return runtimePaths{}, err
		}
		root := filepath.Join(home, ".dockery")
		return runtimePaths{
			root: root, config: filepath.Join(root, "config.yml"),
			metadata: filepath.Join(root, "meta.db"), blobs: filepath.Join(root, "data"),
		}, nil
	}
	// An explicit state directory also supports the existing container
	// volume layout, keeping its SQLite database and registry blobs in place.
	root, err := filepath.Abs(override)
	if err != nil {
		return runtimePaths{}, err
	}
	return runtimePaths{
		root: root, config: filepath.Join(root, "config.yml"),
		metadata: filepath.Join(root, "db", "dockery.db"), blobs: filepath.Join(root, "registry"),
	}, nil
}

func runtimeDefaults(paths runtimePaths) (*conf.Bootstrap, conf.Dockery) {
	configDir := filepath.Join(paths.root, "config")
	dbURL := url.URL{
		Scheme:   "file",
		Path:     paths.metadata,
		RawQuery: "cache=shared&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)",
	}
	bc := &conf.Bootstrap{
		Server: &conf.Server{Http: &conf.Server_HTTP{Addr: defaultListen, Timeout: durationpb.New(30 * time.Second)}},
		Data:   &conf.Data{Database: &conf.Data_Database{Driver: "sqlite", Source: dbURL.String()}},
	}
	dockery := conf.Dockery{
		Keystore: conf.DockeryKeystore{
			PrivatePath: filepath.Join(configDir, "jwt-private.pem"),
			JWKSPath:    filepath.Join(configDir, "jwt-jwks.json"),
		},
		Token:   conf.DockeryToken{Issuer: "dockery-api", Audience: "dockery"},
		Admin:   conf.DockeryAdmin{Username: "admin"},
		Webhook: conf.DockeryWebhook{SecretPath: filepath.Join(configDir, "webhook-secret")},
		Backup:  conf.DockeryBackup{Dir: filepath.Join(paths.root, "backup")},
		Registry: conf.DockeryRegistry{
			FilesystemRoot: paths.blobs,
		},
	}
	return bc, dockery
}

func prepareState(paths runtimePaths) (*os.File, error) {
	for _, dir := range []string{filepath.Dir(paths.metadata), filepath.Join(paths.root, "config")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	file, err := os.OpenFile(filepath.Join(paths.root, ".dockery.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("lock Dockery data directory %s: %w", paths.root, err)
	}
	return file, nil
}

func writeDefaultConfig(path string, bc *conf.Bootstrap, dockery *conf.Dockery) error {
	data := fmt.Sprintf(`server:
  http:
    addr: %q
    timeout: 30s
data:
  database:
    driver: sqlite
    source: %q
dockery:
  registry:
    filesystem_root: %q
  admin:
    username: admin
`, bc.Server.Http.Addr, bc.Data.Database.Source, dockery.Registry.FilesystemRoot)
	return writePrivateFile(path, data)
}

func (path bootstrapPasswordFile) loadOrCreate() (string, error) {
	data, err := os.ReadFile(string(path))
	if err == nil {
		password := strings.TrimSpace(string(data))
		if password == "" {
			return "", fmt.Errorf("bootstrap password file %s is empty", path)
		}
		return password, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	password := rand.Text()
	if err := writePrivateFile(string(path), password+"\n"); err != nil {
		return "", err
	}
	return password, nil
}

func writePrivateFile(path, value string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".dockery-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.WriteString(value)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// Use the same published realm for Distribution and the manifest guard.
func registryPublicURL(listen string) (string, error) {
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("invalid listen address: %w", err)
	}
	if port == "0" {
		return "", errors.New("set a public URL when using a dynamically assigned listening port")
	}
	return "http://localhost:" + port, nil
}

func validatePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil {
		return "", fmt.Errorf("invalid public URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.Path != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("public registry URL must be an HTTP or HTTPS origin")
	}
	return u.String(), nil
}

func gcConfig(c *conf.Dockery, registry *embeddedregistry.Registry) biz.GCConfig {
	cfg := biz.NewGCConfigFromConf(c)
	if registry != nil {
		cfg.Embedded = registry
		cfg.RegistryRootDir = registry.FilesystemRoot()
		cfg.PruneEmptyRepos = cfg.PruneEmptyRepos && cfg.DeleteUntagged && cfg.RegistryRootDir != ""
	}
	return cfg
}
