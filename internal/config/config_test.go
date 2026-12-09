package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndResolve(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "sites.yaml")
	yamlContent := `
out_dir: /srv/out
keys_dir: /srv/keys
known_hosts: /srv/known_hosts
default_host: aerostat02.lmorchard.com
default_user: webdeploy
default_max_delete: 500
default_min_files: 2

sites:
  links.lmorchard.com:
    key: links-deploy
    min_files: 100
  misc.lmorchard.com:
    key: /abs/misc-deploy
    source: misc
    require_index: false
    max_delete: 50
  disabled.example.com:
    key: dis-deploy
    enabled: false
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	sites, err := cfg.Resolve(Overrides{OutDir: "/override/out"})
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if len(sites) != 3 {
		t.Fatalf("expected 3 sites, got %d", len(sites))
	}

	// Sorted order: disabled.example.com, links.lmorchard.com, misc.lmorchard.com
	if sites[0].Name != "disabled.example.com" || sites[0].Enabled {
		t.Fatalf("unexpected site[0]: %+v", sites[0])
	}

	links := sites[1]
	if links.SourceDir != "/override/out/links.lmorchard.com" {
		t.Errorf("links SourceDir = %q", links.SourceDir)
	}
	if links.KeyPath != "/srv/keys/links-deploy" {
		t.Errorf("links KeyPath = %q", links.KeyPath)
	}
	if links.MinFiles != 100 || links.MaxDelete != 500 || !links.RequireIndex {
		t.Errorf("unexpected links limits: %+v", links)
	}
	if links.StrictHostKeyCheck != "yes" {
		t.Errorf("expected StrictHostKeyCheck=yes when known_hosts set, got %q", links.StrictHostKeyCheck)
	}

	misc := sites[2]
	if misc.SourceDir != "/override/out/misc" {
		t.Errorf("misc SourceDir = %q", misc.SourceDir)
	}
	if misc.KeyPath != "/abs/misc-deploy" {
		t.Errorf("misc KeyPath = %q", misc.KeyPath)
	}
	if misc.RequireIndex {
		t.Errorf("expected misc RequireIndex=false")
	}
	if misc.MaxDelete != 50 {
		t.Errorf("expected misc MaxDelete=50, got %d", misc.MaxDelete)
	}
}

func TestResolveValidationErrors(t *testing.T) {
	cfg := &Config{
		Sites: map[string]SiteConfig{
			"links.lmorchard.com": {Host: "aerostat02.lmorchard.com"},
		},
	}
	if _, err := cfg.Resolve(Overrides{}); err == nil {
		t.Fatal("expected error for missing key")
	}

	cfg2 := &Config{
		Sites: map[string]SiteConfig{
			"links.lmorchard.com": {Key: "links-deploy"},
		},
	}
	if _, err := cfg2.Resolve(Overrides{}); err == nil {
		t.Fatal("expected error for missing host")
	}
}
