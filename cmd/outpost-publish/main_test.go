package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lmorchard/outpost-publish/internal/publish"
)

type mockRunner struct {
	ran []string
}

func (m *mockRunner) Run(_ context.Context, name string, args []string, _ []string, _, _ io.Writer) error {
	m.ran = append(m.ran, name+" "+strings.Join(args, " "))
	return nil
}

func setupFixture(t *testing.T) (string, *mockRunner) {
	t.Helper()
	tmp := t.TempDir()
	outDir := filepath.Join(tmp, "out")
	keysDir := filepath.Join(tmp, "keys")
	if err := os.MkdirAll(filepath.Join(outDir, "links.lmorchard.com"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(outDir, "tools.lmorchard.com"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(keysDir, 0o700); err != nil {
		t.Fatal(err)
	}

	_ = os.WriteFile(filepath.Join(outDir, "links.lmorchard.com", "index.html"), []byte("<html>links</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(outDir, "tools.lmorchard.com", "index.html"), []byte("<html>tools</html>"), 0o644)
	_ = os.WriteFile(filepath.Join(keysDir, "links-deploy"), []byte("KEY1"), 0o600)
	_ = os.WriteFile(filepath.Join(keysDir, "tools-deploy"), []byte("KEY2"), 0o600)

	cfgPath := filepath.Join(tmp, "sites.yaml")
	cfg := `
out_dir: ` + outDir + `
keys_dir: ` + keysDir + `
default_host: aerostat02.lmorchard.com
default_user: webdeploy
sites:
  links.lmorchard.com:
    key: links-deploy
  tools.lmorchard.com:
    key: tools-deploy
`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath, &mockRunner{}
}

func TestCLICommands(t *testing.T) {
	cfgPath, runner := setupFixture(t)

	run := func(args ...string) (int, string, string) {
		var out, errBuf bytes.Buffer
		app := &application{
			stdout:    &out,
			stderr:    &errBuf,
			lookupEnv: os.LookupEnv,
			envPath:   filepath.Join(filepath.Dir(cfgPath), ".env"),
			runner:    runner,
		}
		code := app.run(context.Background(), args)
		return code, out.String(), errBuf.String()
	}

	code, stdout, stderr := run("list", "--config", cfgPath)
	if code != 0 {
		t.Fatalf("list failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "links.lmorchard.com") || !strings.Contains(stdout, "tools.lmorchard.com") {
		t.Fatalf("unexpected list stdout: %s", stdout)
	}

	code, stdout, stderr = run("check", "--config", cfgPath, "--all")
	if code != 0 {
		t.Fatalf("check failed (%d): %s", code, stderr)
	}
	if !strings.Contains(stdout, "OK    links.lmorchard.com") {
		t.Fatalf("unexpected check stdout: %s", stdout)
	}

	code, stdout, stderr = run("publish", "--config", cfgPath, "--dry-run", "--json", "tools.lmorchard.com")
	if code != 0 {
		t.Fatalf("publish failed (%d): %s", code, stderr)
	}
	var reps []publish.SiteReport
	if err := json.Unmarshal([]byte(stdout), &reps); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdout)
	}
	if len(reps) != 1 || !reps[0].Published || !reps[0].DryRun {
		t.Fatalf("unexpected report: %+v", reps)
	}
	if len(runner.ran) != 1 || !strings.Contains(runner.ran[0], "-rltzn") {
		t.Fatalf("expected 1 dry-run rsync invocation, got %+v", runner.ran)
	}
}

func TestConfigLockFileAndWait(t *testing.T) {
	cfgPath, runner := setupFixture(t)
	lockPath := filepath.Join(filepath.Dir(cfgPath), "publish.lock")

	// Append lock_file to sites.yaml
	orig, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	updated := "lock_file: " + lockPath + "\n" + string(orig)
	if err := os.WriteFile(cfgPath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}

	// Hold the lock from another open file description
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}

	// With --lock-wait 0, publish fails immediately
	var out1, err1 bytes.Buffer
	app1 := &application{
		stdout:    &out1,
		stderr:    &err1,
		lookupEnv: os.LookupEnv,
		envPath:   filepath.Join(filepath.Dir(cfgPath), ".env"),
		runner:    runner,
	}
	code := app1.run(context.Background(), []string{"publish", "--config", cfgPath, "--dry-run", "--lock-wait", "0", "tools.lmorchard.com"})
	if code == 0 {
		_ = f.Close()
		t.Fatalf("expected non-zero exit when lock held and lock-wait=0")
	}

	// Release lock asynchronously and confirm --lock-wait 1s waits and succeeds
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}()

	var out2, err2 bytes.Buffer
	app2 := &application{
		stdout:    &out2,
		stderr:    &err2,
		lookupEnv: os.LookupEnv,
		envPath:   filepath.Join(filepath.Dir(cfgPath), ".env"),
		runner:    runner,
	}
	code = app2.run(context.Background(), []string{"publish", "--config", cfgPath, "--dry-run", "--lock-wait", "1s", "tools.lmorchard.com"})
	if code != 0 {
		t.Fatalf("expected publish to succeed after lock released, got %d: %s", code, err2.String())
	}
	if len(runner.ran) != 1 {
		t.Fatalf("expected 1 rsync invocation after waiting for lock, got %d", len(runner.ran))
	}
}
