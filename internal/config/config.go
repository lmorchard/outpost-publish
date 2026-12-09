package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultConfigPath = "sites.yaml"
	DefaultOutDir     = "/out"
	DefaultKeysDir    = "/keys"
	DefaultUser       = "webdeploy"
	DefaultMaxDelete  = 500
	DefaultMinFiles   = 1
)

// Config holds the top-level publisher configuration and per-site routing.
type Config struct {
	OutDir              string                `yaml:"out_dir"`
	KeysDir             string                `yaml:"keys_dir"`
	KnownHosts          string                `yaml:"known_hosts"`
	DefaultHost         string                `yaml:"default_host"`
	DefaultUser         string                `yaml:"default_user"`
	DefaultMaxDelete    *int                  `yaml:"default_max_delete"`
	DefaultMinFiles     *int                  `yaml:"default_min_files"`
	DefaultMinBytes     int64                 `yaml:"default_min_bytes"`
	DefaultRequireIndex *bool                 `yaml:"default_require_index"`
	DefaultExcludes     []string              `yaml:"default_excludes"`
	StrictHostKeyCheck  string                `yaml:"strict_host_key_checking"`
	StrictKeyPerms      *bool                 `yaml:"strict_key_perms"`
	LockFile            string                `yaml:"lock_file"`
	LockWait            string                `yaml:"lock_wait"`
	Sites               map[string]SiteConfig `yaml:"sites"`
}

// SiteConfig represents the raw YAML configuration for one site.
type SiteConfig struct {
	Source       string   `yaml:"source"`
	Key          string   `yaml:"key"`
	Host         string   `yaml:"host"`
	User         string   `yaml:"user"`
	RemotePath   string   `yaml:"remote_path"`
	MaxDelete    *int     `yaml:"max_delete"`
	MinFiles     *int     `yaml:"min_files"`
	MinBytes     *int64   `yaml:"min_bytes"`
	RequireIndex *bool    `yaml:"require_index"`
	Delete       *bool    `yaml:"delete"`
	Excludes     []string `yaml:"excludes"`
	Enabled      *bool    `yaml:"enabled"`
}

// ResolvedSite is a fully resolved, validated site target ready for preflight and rsync.
type ResolvedSite struct {
	Name               string
	SourceDir          string
	KeyPath            string
	KnownHosts         string
	Host               string
	User               string
	RemotePath         string
	MaxDelete          int
	MinFiles           int
	MinBytes           int64
	RequireIndex       bool
	Delete             bool
	Excludes           []string
	StrictHostKeyCheck string
	StrictKeyPerms     bool
	Enabled            bool
}

// Overrides allows CLI flags and environment variables to override config file defaults.
type Overrides struct {
	OutDir             string
	KeysDir            string
	KnownHosts         string
	DefaultHost        string
	DefaultUser        string
	AllowLooseKeyPerms bool
}

// LoadEnv reads KEY=VALUE pairs from a .env file if it exists. Missing file is not an error.
func LoadEnv(path string) (map[string]string, error) {
	vals := make(map[string]string)
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return vals, nil
		}
		return nil, err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		vals[k] = v
	}
	return vals, scanner.Err()
}

// LookupEnv resolves a variable from process env first, then .env fallback.
func LookupEnv(lookup func(string) (string, bool), envFile map[string]string, key string) string {
	if lookup != nil {
		if v, ok := lookup(key); ok {
			return v
		}
	}
	if v, ok := envFile[key]; ok {
		return v
	}
	return ""
}

// Load reads and parses a sites YAML config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	return &cfg, nil
}

// Resolve applies defaults and overrides to produce sorted ResolvedSite entries.
func (c *Config) Resolve(ov Overrides) ([]ResolvedSite, error) {
	if len(c.Sites) == 0 {
		return nil, fmt.Errorf("config defines no sites")
	}

	outDir := firstNonEmpty(ov.OutDir, c.OutDir, DefaultOutDir)
	keysDir := firstNonEmpty(ov.KeysDir, c.KeysDir, DefaultKeysDir)
	knownHosts := firstNonEmpty(ov.KnownHosts, c.KnownHosts)
	defaultHost := firstNonEmpty(ov.DefaultHost, c.DefaultHost)
	defaultUser := firstNonEmpty(ov.DefaultUser, c.DefaultUser, DefaultUser)

	defaultMaxDelete := DefaultMaxDelete
	if c.DefaultMaxDelete != nil {
		defaultMaxDelete = *c.DefaultMaxDelete
	}

	defaultMinFiles := DefaultMinFiles
	if c.DefaultMinFiles != nil {
		defaultMinFiles = *c.DefaultMinFiles
	}

	defaultRequireIndex := true
	if c.DefaultRequireIndex != nil {
		defaultRequireIndex = *c.DefaultRequireIndex
	}

	defaultExcludes := []string{".git"}
	if c.DefaultExcludes != nil {
		defaultExcludes = append([]string(nil), c.DefaultExcludes...)
	}

	strictKeyPerms := true
	if c.StrictKeyPerms != nil {
		strictKeyPerms = *c.StrictKeyPerms
	}
	if ov.AllowLooseKeyPerms {
		strictKeyPerms = false
	}

	strictHostCheck := strings.TrimSpace(c.StrictHostKeyCheck)
	if strictHostCheck == "" {
		if knownHosts != "" {
			strictHostCheck = "yes"
		} else {
			strictHostCheck = "accept-new"
		}
	}

	names := make([]string, 0, len(c.Sites))
	for name := range c.Sites {
		names = append(names, name)
	}
	sort.Strings(names)

	resolved := make([]ResolvedSite, 0, len(names))
	for _, name := range names {
		sc := c.Sites[name]
		if strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("site name must not be empty")
		}

		enabled := true
		if sc.Enabled != nil {
			enabled = *sc.Enabled
		}

		sourceRel := strings.TrimSpace(sc.Source)
		if sourceRel == "" {
			sourceRel = name
		}
		sourceDir := sourceRel
		if !filepath.IsAbs(sourceDir) {
			sourceDir = filepath.Join(outDir, sourceRel)
		}

		keyVal := strings.TrimSpace(sc.Key)
		if keyVal == "" {
			return nil, fmt.Errorf("site %q: key is required", name)
		}
		keyPath := keyVal
		if !filepath.IsAbs(keyPath) {
			keyPath = filepath.Join(keysDir, keyVal)
		}

		host := firstNonEmpty(sc.Host, defaultHost)
		if host == "" {
			return nil, fmt.Errorf("site %q: host is required (set site.host or default_host)", name)
		}
		user := firstNonEmpty(sc.User, defaultUser)
		if user == "" {
			return nil, fmt.Errorf("site %q: user must not be empty", name)
		}

		maxDelete := defaultMaxDelete
		if sc.MaxDelete != nil {
			maxDelete = *sc.MaxDelete
		}
		if maxDelete < 0 {
			return nil, fmt.Errorf("site %q: max_delete must be >= 0", name)
		}

		minFiles := defaultMinFiles
		if sc.MinFiles != nil {
			minFiles = *sc.MinFiles
		}
		if minFiles < 0 {
			return nil, fmt.Errorf("site %q: min_files must be >= 0", name)
		}

		minBytes := c.DefaultMinBytes
		if sc.MinBytes != nil {
			minBytes = *sc.MinBytes
		}
		if minBytes < 0 {
			return nil, fmt.Errorf("site %q: min_bytes must be >= 0", name)
		}

		requireIndex := defaultRequireIndex
		if sc.RequireIndex != nil {
			requireIndex = *sc.RequireIndex
		}

		doDelete := true
		if sc.Delete != nil {
			doDelete = *sc.Delete
		}

		excludes := append([]string(nil), defaultExcludes...)
		if sc.Excludes != nil {
			excludes = append([]string(nil), sc.Excludes...)
		}

		resolved = append(resolved, ResolvedSite{
			Name:               name,
			SourceDir:          filepath.Clean(sourceDir),
			KeyPath:            filepath.Clean(keyPath),
			KnownHosts:         cleanIfSet(knownHosts),
			Host:               host,
			User:               user,
			RemotePath:         strings.TrimSpace(sc.RemotePath),
			MaxDelete:          maxDelete,
			MinFiles:           minFiles,
			MinBytes:           minBytes,
			RequireIndex:       requireIndex,
			Delete:             doDelete,
			Excludes:           excludes,
			StrictHostKeyCheck: strictHostCheck,
			StrictKeyPerms:     strictKeyPerms,
			Enabled:            enabled,
		})
	}

	return resolved, nil
}

// ParseBoolEnv parses a boolean env string with fallback.
func ParseBoolEnv(val string, fallback bool) (bool, error) {
	v := strings.TrimSpace(val)
	if v == "" {
		return fallback, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback, err
	}
	return b, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func cleanIfSet(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}
