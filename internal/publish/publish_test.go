package publish

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/lmorchard/outpost-publish/internal/config"
)

type fakeRunner struct {
	calls []fakeCall
	err   error
}

type fakeCall struct {
	name string
	args []string
	env  []string
}

func (f *fakeRunner) Run(_ context.Context, name string, args []string, env []string, stdout, stderr io.Writer) error {
	f.calls = append(f.calls, fakeCall{
		name: name,
		args: append([]string(nil), args...),
		env:  append([]string(nil), env...),
	})
	if f.err != nil {
		_, _ = io.WriteString(stderr, "simulated rsync failure\n")
		return f.err
	}
	_, _ = io.WriteString(stdout, "sent 10 bytes\n")
	return nil
}

func makeValidSite(t *testing.T) config.ResolvedSite {
	t.Helper()
	tmp := t.TempDir()
	src := filepath.Join(tmp, "out", "tools.lmorchard.com")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "index.html"), []byte("<h1>hi</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "style.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	keyPath := filepath.Join(tmp, "tools-deploy")
	if err := os.WriteFile(keyPath, []byte("PRIVATE KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	khPath := filepath.Join(tmp, "known_hosts")
	if err := os.WriteFile(khPath, []byte("aerostat02.lmorchard.com ssh-ed25519 AAAA\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	return config.ResolvedSite{
		Name:               "tools.lmorchard.com",
		SourceDir:          src,
		KeyPath:            keyPath,
		KnownHosts:         khPath,
		Host:               "aerostat02.lmorchard.com",
		User:               "webdeploy",
		RemotePath:         "",
		MaxDelete:          500,
		MinFiles:           2,
		MinBytes:           10,
		RequireIndex:       true,
		Delete:             true,
		Excludes:           []string{".git"},
		StrictHostKeyCheck: "yes",
		StrictKeyPerms:     true,
		Enabled:            true,
	}
}

func TestPreflightGuards(t *testing.T) {
	t.Run("valid site passes", func(t *testing.T) {
		site := makeValidSite(t)
		res := Preflight(site)
		if !res.OK {
			t.Fatalf("expected OK, got error: %s", res.Error)
		}
		if res.Files != 2 || !res.HasIndex {
			t.Fatalf("unexpected preflight counts: %+v", res)
		}
	})

	t.Run("missing index.html fails", func(t *testing.T) {
		site := makeValidSite(t)
		_ = os.Remove(filepath.Join(site.SourceDir, "index.html"))
		site.MinFiles = 1
		res := Preflight(site)
		if res.OK || !strings.Contains(res.Error, "index.html") {
			t.Fatalf("expected index.html failure, got %+v", res)
		}
	})

	t.Run("below min_files fails", func(t *testing.T) {
		site := makeValidSite(t)
		site.MinFiles = 5
		res := Preflight(site)
		if res.OK || !strings.Contains(res.Error, "min_files=5") {
			t.Fatalf("expected min_files failure, got %+v", res)
		}
	})

	t.Run("excluded .git directory is not counted", func(t *testing.T) {
		site := makeValidSite(t)
		gitDir := filepath.Join(site.SourceDir, ".git")
		if err := os.MkdirAll(gitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/main"), 0o644); err != nil {
			t.Fatal(err)
		}
		res := Preflight(site)
		if !res.OK || res.Files != 2 {
			t.Fatalf("expected 2 non-excluded files, got %+v", res)
		}
	})

	t.Run("missing deploy key fails", func(t *testing.T) {
		site := makeValidSite(t)
		_ = os.Remove(site.KeyPath)
		res := Preflight(site)
		if res.OK || !strings.Contains(res.Error, "deploy key") {
			t.Fatalf("expected deploy key failure, got %+v", res)
		}
	})

	t.Run("world-readable deploy key fails when strict", func(t *testing.T) {
		site := makeValidSite(t)
		if err := os.Chmod(site.KeyPath, 0o644); err != nil {
			t.Fatal(err)
		}
		res := Preflight(site)
		if res.OK || !strings.Contains(res.Error, "0644") {
			t.Fatalf("expected key perm failure, got %+v", res)
		}
	})
}

func TestBuildRsyncArgsAndEnvSanitization(t *testing.T) {
	site := makeValidSite(t)
	args := BuildRsyncArgs(site, true)

	want := []string{
		"-rltzn",
		"--omit-dir-times",
		"--delete",
		"--max-delete=500",
		"--exclude", ".git",
		"-e", BuildSSHCommand(site),
		site.SourceDir + "/",
		"webdeploy@aerostat02.lmorchard.com:",
	}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args mismatch:\ngot:  %#v\nwant: %#v", args, want)
	}

	// Ensure -a / -p are never used and IdentitiesOnly=yes is present
	if strings.Contains(args[0], "a") || strings.Contains(args[0], "p") {
		t.Fatalf("flags must never include -a or -p: %q", args[0])
	}
	sshCmd := BuildSSHCommand(site)
	if !strings.Contains(sshCmd, "IdentitiesOnly=yes") || !strings.Contains(sshCmd, "StrictHostKeyChecking=yes") {
		t.Fatalf("missing required SSH isolation flags: %q", sshCmd)
	}

	// Ensure SSH_AUTH_SOCK is stripped
	t.Setenv("SSH_AUTH_SOCK", "/tmp/agent.sock")
	runner := &fakeRunner{}
	rep := RunSite(context.Background(), site, Options{DryRun: true, Runner: runner})
	if !rep.Published {
		t.Fatalf("expected Published=true, got error: %s", rep.Error)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("expected 1 runner call, got %d", len(runner.calls))
	}
	for _, env := range runner.calls[0].env {
		if strings.HasPrefix(env, "SSH_AUTH_SOCK=") {
			t.Fatalf("SSH_AUTH_SOCK leaked into rsync subprocess env")
		}
	}
}

func TestRunSiteAbortsBeforeRsyncOnPreflightFailure(t *testing.T) {
	site := makeValidSite(t)
	_ = os.Remove(site.KeyPath)
	runner := &fakeRunner{}

	rep := RunSite(context.Background(), site, Options{Runner: runner})
	if rep.Published {
		t.Fatal("expected Published=false")
	}
	if len(runner.calls) != 0 {
		t.Fatalf("rsync should NOT be invoked when preflight fails, got %d calls", len(runner.calls))
	}
}

func TestRunSiteReportsRsyncError(t *testing.T) {
	site := makeValidSite(t)
	runner := &fakeRunner{err: errors.New("exit status 23")}
	rep := RunSite(context.Background(), site, Options{Runner: runner})
	if rep.Published || !strings.Contains(rep.Error, "simulated rsync failure") {
		t.Fatalf("expected rsync stderr in error, got %+v", rep)
	}
}
