// Package embeddedregistry wires Distribution into Dockery's process.
package embeddedregistry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/distribution/distribution/v3/configuration"
	_ "github.com/distribution/distribution/v3/registry/auth/token"
	"github.com/distribution/distribution/v3/registry/handlers"
	_ "github.com/distribution/distribution/v3/registry/proxy"
	"github.com/distribution/distribution/v3/registry/storage"
	"github.com/distribution/distribution/v3/registry/storage/driver"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/azure"
	"github.com/distribution/distribution/v3/registry/storage/driver/factory"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/filesystem"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/gcs"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/inmemory"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/middleware/cloudfront"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/middleware/redirect"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/middleware/rewrite"
	_ "github.com/distribution/distribution/v3/registry/storage/driver/s3-aws"
	"github.com/sirupsen/logrus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"golang.org/x/sync/semaphore"
)

const (
	registrySlots = 1 << 32
	webhookPath   = "/api/internal/registry-events"
)

// Registry shares one Distribution handler between the public server and a
// loopback listener for Dockery's own API client and manifest policy checks.
type Registry struct {
	config   *configuration.Configuration
	listener net.Listener
	direct   *http.Server
	app      *handlers.App
	handler  http.Handler
	tracing  *sdktrace.TracerProvider
	driver   driver.StorageDriver
	uploads  uploadPurge
	slots    *semaphore.Weighted
	ctx      context.Context
	cancel   context.CancelFunc
	workers  sync.WaitGroup
}

func New(dataDir, filesystemRoot string) (*Registry, error) {
	config, uploads, err := registryConfig(dataDir, filesystemRoot)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind internal registry: %w", err)
	}
	config.HTTP.Addr = listener.Addr().String()
	lifetime, cancel := context.WithCancel(context.Background())
	return &Registry{
		config: config, listener: listener, uploads: uploads,
		slots: semaphore.NewWeighted(registrySlots), ctx: lifetime, cancel: cancel,
	}, nil
}

func (r *Registry) UpstreamURL() string {
	return "http://" + r.listener.Addr().String()
}

func (r *Registry) FilesystemRoot() string {
	if r.config.Storage.Type() != "filesystem" {
		return ""
	}
	root, _ := r.config.Storage.Parameters()["rootdirectory"].(string)
	return root
}

// Configure runs after Dockery has generated the JWKS file and webhook secret.
// Distribution's handler constructor panics on invalid driver/auth settings.
func (r *Registry) Configure(realm, issuer, audience, jwksPath, webhookSecret string) (err error) {
	defer func() {
		if reason := recover(); reason != nil {
			err = fmt.Errorf("configure Distribution: %v", reason)
		}
	}()
	r.config.Auth = configuration.Auth{"token": {
		"realm": realm, "issuer": issuer, "service": audience,
		"jwks": jwksPath, "signingalgorithms": []any{"EdDSA"},
	}}
	r.config.Notifications.Endpoints = append(r.config.Notifications.Endpoints, configuration.Endpoint{
		Name:      "dockery-cache",
		URL:       r.UpstreamURL() + webhookPath,
		Headers:   http.Header{"Authorization": {"Bearer " + webhookSecret}},
		Timeout:   5 * time.Second,
		Threshold: 10,
		Backoff:   time.Second,
	})
	// Upstream logs notification authorization headers at info level.
	logrus.SetLevel(logrus.WarnLevel)
	r.driver, err = factory.Create(r.ctx, r.config.Storage.Type(), r.config.Storage.Parameters())
	if err != nil {
		return fmt.Errorf("open registry storage: %w", err)
	}
	r.app = handlers.NewApp(r.ctx, r.config)
	r.handler = r.app
	if endpoint := strings.TrimSpace(os.Getenv("DOCKERY_OTEL_ENDPOINT")); endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return errors.New("DOCKERY_OTEL_ENDPOINT must be a valid HTTP(S) URL")
		}
		if u.Path == "" || u.Path == "/" {
			u.Path = "/v1/traces"
		}
		exporter, err := otlptracehttp.New(r.ctx, otlptracehttp.WithEndpointURL(u.String()))
		if err != nil {
			return fmt.Errorf("configure registry tracing: %w", err)
		}
		r.tracing = sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
		r.handler = otelhttp.NewHandler(r.app, "distribution", otelhttp.WithTracerProvider(r.tracing))
	}
	return nil
}

func (r *Registry) Start(api http.Handler) {
	direct := http.NewServeMux()
	direct.HandleFunc("/v2/", r.serveDistribution)
	direct.Handle(webhookPath, api)
	r.direct = &http.Server{Handler: direct, ReadHeaderTimeout: 10 * time.Second}

	r.workers.Go(func() {
		if err := r.direct.Serve(r.listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logrus.Errorf("internal registry server: %v", err)
		}
	})
	if r.uploads.enabled {
		r.workers.Go(r.purgeUploads)
	}
}

func (r *Registry) PublicHandler(api, ui http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		path := req.URL.Path
		switch {
		case path == "/api/internal" || strings.HasPrefix(path, "/api/internal/"):
			http.NotFound(w, req)
		case path == "/v2":
			http.Redirect(w, req, "/v2/", http.StatusPermanentRedirect)
		case strings.HasPrefix(path, "/v2/") && !manifestPut(req):
			r.serveDistribution(w, req)
		case strings.HasPrefix(path, "/v2/"),
			path == "/api", strings.HasPrefix(path, "/api/"),
			path == "/token", path == "/healthz", path == "/readyz", path == "/ping":
			api.ServeHTTP(w, req)
		default:
			if ui == nil {
				http.NotFound(w, req)
			} else {
				ui.ServeHTTP(w, req)
			}
		}
	})
}

func manifestPut(req *http.Request) bool {
	if req.Method != http.MethodPut {
		return false
	}
	const manifests = "/manifests/"
	path := req.URL.Path[len("/v2/"):]
	index := strings.LastIndex(path, manifests)
	if index <= 0 {
		return false
	}
	ref := path[index+len(manifests):]
	return ref != "" && !strings.Contains(ref, "/")
}

func (r *Registry) serveDistribution(w http.ResponseWriter, req *http.Request) {
	if r.ctx.Err() != nil || !r.slots.TryAcquire(1) {
		w.Header().Set("Docker-Distribution-Api-Version", "registry/2.0")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"errors":[{"code":"UNAVAILABLE","message":"registry maintenance in progress"}]}`))
		return
	}
	defer r.slots.Release(1)
	r.handler.ServeHTTP(w, req)
}

// WithExclusiveAccess rejects incoming registry operations, then waits for
// active uploads and other storage operations to drain before running GC.
func (r *Registry) WithExclusiveAccess(ctx context.Context, run func(context.Context) (string, error)) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(r.ctx, cancel)
	defer stop()
	if err := r.slots.Acquire(ctx, registrySlots); err != nil {
		return "", fmt.Errorf("drain registry operations: %w", err)
	}
	defer r.slots.Release(registrySlots)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return run(ctx)
}

func (r *Registry) Collect(ctx context.Context, removeUntagged bool) (string, error) {
	namespace, err := storage.NewRegistry(ctx, r.driver, storage.EnableDelete)
	if err != nil {
		return "", err
	}
	// Keep the API response bounded. Distribution's verbose mode writes
	// one line per object to process stdout.
	err = storage.MarkAndSweep(ctx, r.driver, namespace, storage.GCOpts{
		RemoveUntagged: removeUntagged,
		Quiet:          true,
	})
	if err != nil {
		return "", err
	}
	return "Distribution mark-and-sweep completed", nil
}

func (r *Registry) purgeUploads() {
	ticker := time.NewTicker(r.uploads.interval)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			if err := r.slots.Acquire(r.ctx, 1); err != nil {
				return
			}
			_, errs := storage.PurgeUploads(r.ctx, r.driver, time.Now().Add(-r.uploads.age), !r.uploads.dryRun)
			r.slots.Release(1)
			for _, err := range errs {
				logrus.Warnf("purge registry uploads: %v", err)
			}
		}
	}
}

func (r *Registry) Close() error {
	r.cancel()
	var err error
	if r.direct != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err = r.direct.Shutdown(ctx); err != nil {
			err = errors.Join(err, r.direct.Close())
		}
	} else {
		err = r.listener.Close()
	}
	r.workers.Wait()
	// GC and its filesystem cleanup must finish before the data directory
	// lock can be released by the main program.
	_ = r.slots.Acquire(context.Background(), registrySlots)
	defer r.slots.Release(registrySlots)
	if r.app != nil {
		err = errors.Join(err, r.app.Shutdown())
	}
	if r.tracing != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = errors.Join(err, r.tracing.Shutdown(ctx))
	}
	return err
}
