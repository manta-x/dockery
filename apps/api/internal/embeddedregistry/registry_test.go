package embeddedregistry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sync/semaphore"
)

func TestManifestPutUsesTagGuard(t *testing.T) {
	registry := &Registry{
		ctx:   t.Context(),
		slots: semaphore.NewWeighted(registrySlots),
		handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusAccepted)
		}),
	}
	handler := registry.PublicHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}), nil)
	for _, tc := range []struct {
		method string
		path   string
		status int
	}{
		{http.MethodPut, "/v2/team/manifests/app/manifests/one", http.StatusNoContent},
		{http.MethodGet, "/v2/team/manifests/app/manifests/one", http.StatusAccepted},
		{http.MethodPut, "/v2/team/app/blobs/uploads/upload", http.StatusAccepted},
		{http.MethodPost, webhookPath, http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status {
			t.Errorf("%s %s returned %d, want %d", tc.method, tc.path, rec.Code, tc.status)
		}
	}
}

func TestGarbageCollectionDrainsRegistryRequests(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	registry := &Registry{ctx: ctx, slots: semaphore.NewWeighted(registrySlots)}
	if err := registry.slots.Acquire(ctx, 1); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		_, err := registry.WithExclusiveAccess(ctx, func(context.Context) (string, error) {
			close(started)
			return "", nil
		})
		finished <- err
	}()

	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for registry.slots.TryAcquire(1) {
		registry.slots.Release(1)
		select {
		case <-ctx.Done():
			registry.slots.Release(1)
			t.Fatal("GC did not start draining registry operations")
		case <-tick.C:
		}
	}
	rec := httptest.NewRecorder()
	registry.serveDistribution(rec, httptest.NewRequest(http.MethodPut, "/v2/demo/blobs/uploads/id", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("request during drain returned %d, want 503", rec.Code)
	}
	select {
	case <-started:
		t.Error("GC started before the active request finished")
	default:
	}
	registry.slots.Release(1)
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if !registry.slots.TryAcquire(1) {
		t.Fatal("registry did not reopen after GC")
	}
	registry.slots.Release(1)
}

func TestRegistryStorageEnvironment(t *testing.T) {
	t.Setenv("REGISTRY_STORAGE", "s3")
	t.Setenv("REGISTRY_STORAGE_S3_BUCKET", "dockery-test")
	t.Setenv("REGISTRY_STORAGE_MAINTENANCE_UPLOADPURGING_ENABLED", "false")
	t.Setenv("REGISTRY_HTTP_SECRET", "")

	dataDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dataDir, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg, purge, err := registryConfig(dataDir, filepath.Join(dataDir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.Type() != "s3" || cfg.Storage.Parameters()["bucket"] != "dockery-test" {
		t.Fatalf("storage environment was not applied: %s", cfg.Storage.Type())
	}
	if purge.enabled {
		t.Fatal("upload purge should use the configured disabled state")
	}
	next, _, err := registryConfig(dataDir, filepath.Join(dataDir, "data"))
	if err != nil || cfg.HTTP.Secret == "" || cfg.HTTP.Secret != next.HTTP.Secret {
		t.Fatalf("registry upload signing secret was not persisted: %v", err)
	}
}
