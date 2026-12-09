package publish

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lmorchard/outpost-publish/internal/config"
)

// PreflightResult summarizes the content and credential checks for a site.
type PreflightResult struct {
	Site       string `json:"site"`
	SourceDir  string `json:"source_dir"`
	KeyPath    string `json:"key_path"`
	Target     string `json:"target"`
	Files      int    `json:"files"`
	TotalBytes int64  `json:"total_bytes"`
	HasIndex   bool   `json:"has_index"`
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
}

// Target returns the rsync destination string (e.g. webdeploy@aerostat02.lmorchard.com:).
func Target(site config.ResolvedSite) string {
	return fmt.Sprintf("%s@%s:%s", site.User, site.Host, site.RemotePath)
}

// Preflight verifies all safety invariants before invoking rsync.
//
// Invariants enforced:
//  1. Source directory exists, is a directory, and meets min_files / min_bytes / index.html floors.
//  2. Explicit SSH private key exists, is a regular file, and is not group/world-readable (when strict).
//  3. known_hosts exists as a regular file if configured.
func Preflight(site config.ResolvedSite) PreflightResult {
	res := PreflightResult{
		Site:      site.Name,
		SourceDir: site.SourceDir,
		KeyPath:   site.KeyPath,
		Target:    Target(site),
	}

	fail := func(err error) PreflightResult {
		res.OK = false
		res.Error = err.Error()
		return res
	}

	// 1. Source directory check
	srcInfo, err := os.Stat(site.SourceDir)
	if err != nil {
		return fail(fmt.Errorf("source directory %s: %w", site.SourceDir, err))
	}
	if !srcInfo.IsDir() {
		return fail(fmt.Errorf("source path %s is not a directory", site.SourceDir))
	}

	// Walk source directory (counting non-excluded regular files)
	excludeSet := make(map[string]struct{}, len(site.Excludes))
	for _, ex := range site.Excludes {
		if ex = strings.TrimSpace(ex); ex != "" {
			excludeSet[ex] = struct{}{}
		}
	}

	var fileCount int
	var totalBytes int64
	err = filepath.WalkDir(site.SourceDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == site.SourceDir {
			return nil
		}
		name := d.Name()
		if _, excluded := excludeSet[name]; excluded {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fileCount++
		totalBytes += info.Size()
		return nil
	})
	if err != nil {
		return fail(fmt.Errorf("walking source %s: %w", site.SourceDir, err))
	}

	res.Files = fileCount
	res.TotalBytes = totalBytes

	indexPath := filepath.Join(site.SourceDir, "index.html")
	if idxInfo, err := os.Stat(indexPath); err == nil && !idxInfo.IsDir() && idxInfo.Size() > 0 {
		res.HasIndex = true
	}

	if fileCount < site.MinFiles {
		return fail(fmt.Errorf("source %s has %d file(s), below min_files=%d (refusing to publish)", site.SourceDir, fileCount, site.MinFiles))
	}
	if totalBytes < site.MinBytes {
		return fail(fmt.Errorf("source %s has %d byte(s), below min_bytes=%d (refusing to publish)", site.SourceDir, totalBytes, site.MinBytes))
	}
	if site.RequireIndex && !res.HasIndex {
		return fail(fmt.Errorf("source %s missing non-empty index.html (set require_index: false if intentional)", site.SourceDir))
	}

	// 2. Explicit deploy key check (load-bearing for rrsync directory isolation)
	keyInfo, err := os.Stat(site.KeyPath)
	if err != nil {
		return fail(fmt.Errorf("deploy key %s: %w", site.KeyPath, err))
	}
	if !keyInfo.Mode().IsRegular() {
		return fail(fmt.Errorf("deploy key %s is not a regular file", site.KeyPath))
	}
	if site.StrictKeyPerms && keyInfo.Mode().Perm()&0o077 != 0 {
		return fail(fmt.Errorf("deploy key %s has overly permissive mode %04o (must not be group/world accessible)", site.KeyPath, keyInfo.Mode().Perm()))
	}

	// 3. Optional known_hosts check
	if site.KnownHosts != "" {
		khInfo, err := os.Stat(site.KnownHosts)
		if err != nil {
			return fail(fmt.Errorf("known_hosts %s: %w", site.KnownHosts, err))
		}
		if !khInfo.Mode().IsRegular() {
			return fail(fmt.Errorf("known_hosts %s is not a regular file", site.KnownHosts))
		}
	}

	res.OK = true
	return res
}
