package embeddedregistry

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/distribution/distribution/v3/configuration"
)

const registryDefaults = `version: 0.1
storage:
  filesystem:
    rootdirectory: ignored
  delete:
    enabled: true
  maintenance:
    uploadpurging:
      enabled: true
      age: 168h
      interval: 24h
      dryrun: false
http:
  headers:
    X-Content-Type-Options: [nosniff]
auth:
  token:
    realm: http://localhost:6000/token
`

type uploadPurge struct {
	enabled  bool
	dryRun   bool
	age      time.Duration
	interval time.Duration
}

func registryConfig(dataDir, filesystemRoot string) (cfg *configuration.Configuration, purge uploadPurge, err error) {
	defer func() {
		if reason := recover(); reason != nil {
			err = fmt.Errorf("parse Distribution configuration: %v", reason)
		}
	}()
	cfg, err = configuration.Parse(strings.NewReader(registryDefaults))
	if err != nil {
		return nil, purge, err
	}
	if cfg.Storage.Type() == "filesystem" {
		params := cfg.Storage.Parameters()
		if params == nil {
			params = configuration.Parameters{}
			cfg.Storage["filesystem"] = params
		}
		if os.Getenv("REGISTRY_STORAGE_FILESYSTEM_ROOTDIRECTORY") == "" {
			params["rootdirectory"] = filesystemRoot
		}
		root, ok := params["rootdirectory"].(string)
		if !ok || root == "" {
			return nil, purge, fmt.Errorf("registry filesystem root directory is required")
		}
		if err := os.MkdirAll(root, 0o700); err != nil {
			return nil, purge, fmt.Errorf("create registry storage: %w", err)
		}
	}
	// Keep blob descriptor lookups consistent immediately after GC.
	delete(cfg.Storage, "cache")
	purge, err = configureUploadPurge(cfg)
	if err != nil {
		return nil, purge, err
	}

	cfg.HTTP.Prefix = ""
	cfg.HTTP.RelativeURLs = true
	cfg.HTTP.Debug.Prometheus.Enabled = false
	if cfg.HTTP.Secret == "" {
		cfg.HTTP.Secret, err = registrySecret(filepath.Join(dataDir, "config", "registry-secret"))
	}
	return cfg, purge, err
}

// Run the upstream purge routine under the same gate as the rest of the
// registry. Distribution's default ticker does not stop on cancellation.
func configureUploadPurge(cfg *configuration.Configuration) (uploadPurge, error) {
	maintenance := cfg.Storage["maintenance"]
	if maintenance == nil {
		maintenance = configuration.Parameters{}
		cfg.Storage["maintenance"] = maintenance
	}
	purge := uploadPurge{enabled: true, age: 7 * 24 * time.Hour, interval: 24 * time.Hour}
	raw, configured := maintenance["uploadpurging"]
	maintenance["uploadpurging"] = map[any]any{"enabled": false}
	if !configured {
		return purge, nil
	}
	options := make(map[string]any)
	switch values := raw.(type) {
	case map[string]any:
		options = values
	case map[any]any:
		for key, value := range values {
			if key, ok := key.(string); ok {
				options[key] = value
			}
		}
	default:
		return uploadPurge{}, fmt.Errorf("registry storage uploadpurging must be a map, got %T", raw)
	}
	if enabled, ok := options["enabled"].(bool); ok {
		purge.enabled = enabled
	}
	purge.dryRun, _ = options["dryrun"].(bool)
	if !purge.enabled {
		return purge, nil
	}
	for key, field := range map[string]*time.Duration{"age": &purge.age, "interval": &purge.interval} {
		if raw, configured := options[key]; configured {
			duration, err := time.ParseDuration(fmt.Sprint(raw))
			if err != nil || duration <= 0 {
				return uploadPurge{}, fmt.Errorf("registry storage uploadpurging %s must be a positive duration", key)
			}
			*field = duration
		}
	}
	return purge, nil
}

func registrySecret(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		if value := strings.TrimSpace(string(raw)); value != "" {
			return value, nil
		}
		return "", fmt.Errorf("registry secret at %s is empty", path)
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	var entropy [32]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", err
	}
	value := hex.EncodeToString(entropy[:])
	tmp, err := os.CreateTemp(filepath.Dir(path), "registry-secret-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.WriteString(value + "\n")
	closeErr := tmp.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return value, nil
}
