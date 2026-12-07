package main

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestHomeDefaultsAndYAMLOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	paths, err := resolvePaths("")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(home, ".dockery")
	if paths.config != filepath.Join(root, "config.yml") ||
		paths.metadata != filepath.Join(root, "meta.db") || paths.blobs != filepath.Join(root, "data") {
		t.Fatalf("unexpected native layout: %+v", paths)
	}
	bc, dockery := runtimeDefaults(paths)
	if bc.Server.Http.Addr != "127.0.0.1:6000" {
		t.Fatalf("unexpected default listener: %s", bc.Server.Http.Addr)
	}
	lock, err := prepareState(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := writeDefaultConfig(paths.config, bc, &dockery); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(paths.config, bc, &dockery); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.config, []byte("server:\n  http:\n    addr: 127.0.0.1:16000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadConfig(paths.config, bc, &dockery); err != nil {
		t.Fatal(err)
	}
	source, err := url.Parse(bc.Data.Database.Source)
	if err != nil || source.Path != paths.metadata || bc.Server.Http.Addr != "127.0.0.1:16000" {
		t.Fatalf("YAML must override the listener and preserve SQLite defaults: %s, %s", bc.Server.Http.Addr, bc.Data.Database.Source)
	}
}

func TestBootstrapPasswordFile(t *testing.T) {
	path := bootstrapPasswordFile(filepath.Join(t.TempDir(), "admin-password"))
	password, err := path.loadOrCreate()
	if err != nil || len(password) < 20 {
		t.Fatalf("bootstrap password was not generated: %v", err)
	}
	info, err := os.Stat(string(path))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("bootstrap password file is not private: %v", err)
	}
	next, err := path.loadOrCreate()
	if err != nil || next != password {
		t.Fatalf("bootstrap password changed after restarting: %v", err)
	}
}
