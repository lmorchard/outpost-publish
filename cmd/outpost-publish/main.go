package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lmorchard/outpost-publish/internal/config"
	"github.com/lmorchard/outpost-publish/internal/publish"
)

var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

type application struct {
	stdout    io.Writer
	stderr    io.Writer
	lookupEnv func(string) (string, bool)
	envPath   string
	runner    publish.CommandRunner
}

func main() {
	app := &application{
		stdout:    os.Stdout,
		stderr:    os.Stderr,
		lookupEnv: os.LookupEnv,
		envPath:   ".env",
	}
	os.Exit(app.run(context.Background(), os.Args[1:]))
}

func (a *application) run(ctx context.Context, args []string) int {
	if len(args) == 0 {
		a.printUsage(a.stderr)
		return 1
	}

	switch args[0] {
	case "publish":
		return a.runPublish(ctx, args[1:])
	case "check":
		return a.runCheck(args[1:])
	case "list":
		return a.runList(args[1:])
	case "version", "-v", "--version":
		fmt.Fprintf(a.stdout, "outpost-publish %s (commit: %s, built: %s)\n", version, commit, date)
		return 0
	case "help", "-h", "--help":
		a.printUsage(a.stdout)
		return 0
	default:
		fmt.Fprintf(a.stderr, "Unknown command: %s\n\n", args[0])
		a.printUsage(a.stderr)
		return 1
	}
}

func (a *application) printUsage(w io.Writer) {
	fmt.Fprint(w, `outpost-publish - Safe, key-isolated rsync publisher for static outpost sites

Usage:
  outpost-publish publish [flags] [--all | <site>...]
  outpost-publish check   [flags] [--all | <site>...]
  outpost-publish list    [flags]
  outpost-publish version

Commands:
  publish   Run pre-flight checks and rsync site(s) to their configured destinations
  check     Run pre-flight content, key, and host checks without transferring files
  list      List configured sites and resolved source/key/target settings

Environment overrides (applied over config file defaults when flags are omitted):
  OUTPOST_PUBLISH_CONFIG         Config YAML path (default: sites.yaml)
  OUTPOST_PUBLISH_OUT_DIR        Root directory containing site output folders
  OUTPOST_PUBLISH_KEYS_DIR       Directory containing per-site SSH deploy keys
  OUTPOST_PUBLISH_KNOWN_HOSTS    Path to verified SSH known_hosts file
  OUTPOST_PUBLISH_HOST           Default target SSH host
  OUTPOST_PUBLISH_USER           Default target SSH user
  OUTPOST_PUBLISH_LOCK           Optional lockfile path for serializing runs
  OUTPOST_PUBLISH_LOCK_WAIT      Max wait for lockfile (default: 5m; 0 = fail immediately)
`)
}

type commonFlags struct {
	configPath         string
	outDir             string
	keysDir            string
	knownHosts         string
	host               string
	user               string
	allowLooseKeyPerms bool
	jsonOut            bool
}

func (a *application) bindCommonFlags(fs *flag.FlagSet, envFile map[string]string, cf *commonFlags) {
	defaultCfg := firstNonEmpty(
		config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_CONFIG"),
		config.DefaultConfigPath,
	)
	fs.StringVar(&cf.configPath, "config", defaultCfg, "path to sites.yaml configuration file")
	fs.StringVar(&cf.outDir, "out-dir", config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_OUT_DIR"), "override out_dir")
	fs.StringVar(&cf.keysDir, "keys-dir", config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_KEYS_DIR"), "override keys_dir")
	fs.StringVar(&cf.knownHosts, "known-hosts", config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_KNOWN_HOSTS"), "override known_hosts path")
	fs.StringVar(&cf.host, "host", config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_HOST"), "override default_host")
	fs.StringVar(&cf.user, "user", config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_USER"), "override default_user")
	fs.BoolVar(&cf.allowLooseKeyPerms, "allow-loose-key-perms", false, "allow SSH keys with group/world permissions (not recommended)")
	fs.BoolVar(&cf.jsonOut, "json", false, "emit machine-readable JSON summary")
}

func (a *application) loadConfigAndResolve(cf commonFlags) (*config.Config, []config.ResolvedSite, error) {
	cfg, err := config.Load(cf.configPath)
	if err != nil {
		return nil, nil, err
	}
	sites, err := cfg.Resolve(config.Overrides{
		OutDir:             cf.outDir,
		KeysDir:            cf.keysDir,
		KnownHosts:         cf.knownHosts,
		DefaultHost:        cf.host,
		DefaultUser:        cf.user,
		AllowLooseKeyPerms: cf.allowLooseKeyPerms,
	})
	if err != nil {
		return nil, nil, err
	}
	return cfg, sites, nil
}

func (a *application) loadAndResolve(cf commonFlags) ([]config.ResolvedSite, error) {
	_, sites, err := a.loadConfigAndResolve(cf)
	return sites, err
}

func (a *application) runList(args []string) int {
	envFile, _ := config.LoadEnv(a.envPath)
	fs := flag.NewFlagSet("outpost-publish list", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	var cf commonFlags
	a.bindCommonFlags(fs, envFile, &cf)

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	sites, err := a.loadAndResolve(cf)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: %v\n", err)
		return 1
	}

	if cf.jsonOut {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(sites)
		return 0
	}

	for _, s := range sites {
		status := "enabled"
		if !s.Enabled {
			status = "disabled"
		}
		fmt.Fprintf(a.stdout, "%-24s [%s] %s -> %s (key: %s, max-delete: %d, min-files: %d)\n",
			s.Name, status, s.SourceDir, publish.Target(s), s.KeyPath, s.MaxDelete, s.MinFiles)
	}
	return 0
}

func (a *application) runCheck(args []string) int {
	envFile, _ := config.LoadEnv(a.envPath)
	fs := flag.NewFlagSet("outpost-publish check", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	var cf commonFlags
	var all bool
	a.bindCommonFlags(fs, envFile, &cf)
	fs.BoolVar(&all, "all", false, "check all enabled sites")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	sites, err := a.loadAndResolve(cf)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: %v\n", err)
		return 1
	}

	targets, err := selectSites(sites, fs.Args(), all)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: %v\n", err)
		return 1
	}

	results := make([]publish.PreflightResult, 0, len(targets))
	failed := 0
	for _, s := range targets {
		res := publish.Preflight(s)
		results = append(results, res)
		if !res.OK {
			failed++
		}
		if !cf.jsonOut {
			if res.OK {
				fmt.Fprintf(a.stdout, "OK    %-24s files=%d bytes=%d target=%s\n", res.Site, res.Files, res.TotalBytes, res.Target)
			} else {
				fmt.Fprintf(a.stderr, "FAIL  %-24s %s\n", res.Site, res.Error)
			}
		}
	}

	if cf.jsonOut {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(results)
	}

	if failed > 0 {
		return 1
	}
	return 0
}

func (a *application) runPublish(ctx context.Context, args []string) int {
	envFile, _ := config.LoadEnv(a.envPath)
	fs := flag.NewFlagSet("outpost-publish publish", flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	var cf commonFlags
	var all, dryRun, verbose, failFast bool
	lockPath := config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_LOCK")
	lockWaitStr := config.LookupEnv(a.lookupEnv, envFile, "OUTPOST_PUBLISH_LOCK_WAIT")

	a.bindCommonFlags(fs, envFile, &cf)
	fs.BoolVar(&all, "all", false, "publish all enabled sites")
	fs.BoolVar(&dryRun, "dry-run", false, "pass -n to rsync without transferring or deleting")
	fs.BoolVar(&verbose, "verbose", false, "pass -v to rsync and stream rsync output")
	fs.BoolVar(&failFast, "fail-fast", false, "stop immediately on first site failure")
	fs.StringVar(&lockPath, "lock", lockPath, "optional lockfile path to prevent overlapping runs")
	fs.StringVar(&lockWaitStr, "lock-wait", lockWaitStr, "max duration to wait for lockfile (default: 5m; 0 = fail immediately)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	cfg, sites, err := a.loadConfigAndResolve(cf)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: %v\n", err)
		return 1
	}

	targets, err := selectSites(sites, fs.Args(), all)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: %v\n", err)
		return 1
	}

	lockPath = firstNonEmpty(lockPath, cfg.LockFile)
	lockWaitStr = firstNonEmpty(lockWaitStr, cfg.LockWait, "5m")
	lockWait, err := parseDurationOrZero(lockWaitStr)
	if err != nil {
		fmt.Fprintf(a.stderr, "error: invalid lock-wait %q: %v\n", lockWaitStr, err)
		return 1
	}

	if lockPath != "" {
		release, err := acquireLock(ctx, lockPath, lockWait)
		if err != nil {
			fmt.Fprintf(a.stderr, "error: %v\n", err)
			return 1
		}
		defer release()
	}

	reports := make([]publish.SiteReport, 0, len(targets))
	failed := 0
	for _, s := range targets {
		opts := publish.Options{
			DryRun:  dryRun,
			Verbose: verbose,
			Runner:  a.runner,
		}
		if verbose && !cf.jsonOut {
			opts.Stdout = a.stdout
			opts.Stderr = a.stderr
		}

		rep := publish.RunSite(ctx, s, opts)
		reports = append(reports, rep)
		if !rep.Published {
			failed++
			if !cf.jsonOut {
				fmt.Fprintf(a.stderr, "FAIL  %-24s (%dms) %s\n", s.Name, rep.DurationMs, rep.Error)
			}
			if failFast {
				break
			}
			continue
		}
		if !cf.jsonOut {
			mode := "PUBLISHED"
			if dryRun {
				mode = "DRY-RUN  "
			}
			fmt.Fprintf(a.stdout, "%s %-24s files=%d bytes=%d (%dms) -> %s\n",
				mode, s.Name, rep.Preflight.Files, rep.Preflight.TotalBytes, rep.DurationMs, rep.Preflight.Target)
		}
	}

	if cf.jsonOut {
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(reports)
	}

	if failed > 0 {
		return 1
	}
	return 0
}

func selectSites(allSites []config.ResolvedSite, requested []string, all bool) ([]config.ResolvedSite, error) {
	if all && len(requested) > 0 {
		return nil, fmt.Errorf("cannot specify both --all and explicit site names")
	}
	if !all && len(requested) == 0 {
		return nil, fmt.Errorf("specify --all or one or more site names")
	}

	byName := make(map[string]config.ResolvedSite, len(allSites))
	for _, s := range allSites {
		byName[s.Name] = s
	}

	if all {
		var enabled []config.ResolvedSite
		for _, s := range allSites {
			if s.Enabled {
				enabled = append(enabled, s)
			}
		}
		if len(enabled) == 0 {
			return nil, fmt.Errorf("no enabled sites configured")
		}
		return enabled, nil
	}

	selected := make([]config.ResolvedSite, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, name := range requested {
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		s, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown site %q", name)
		}
		selected = append(selected, s)
	}
	return selected, nil
}

func parseDurationOrZero(raw string) (time.Duration, error) {
	v := strings.TrimSpace(raw)
	if v == "" || v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return 0, err
	}
	if d < 0 {
		return 0, fmt.Errorf("duration must be >= 0")
	}
	return d, nil
}

func acquireLock(ctx context.Context, path string, wait time.Duration) (func(), error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create lock dir: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}

	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if wait <= 0 || !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, fmt.Errorf("another publish run is active (lock %s): %w", path, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("timed out after %s waiting for lock %s", wait, path)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("cancelled waiting for lock %s: %w", path, ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
