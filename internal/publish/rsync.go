package publish

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lmorchard/outpost-publish/internal/config"
)

// Options controls publish execution.
type Options struct {
	DryRun  bool
	Verbose bool
	Stdout  io.Writer
	Stderr  io.Writer
	Runner  CommandRunner
}

// CommandRunner abstracts subprocess execution for testing.
type CommandRunner interface {
	Run(ctx context.Context, name string, args []string, env []string, stdout, stderr io.Writer) error
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, args []string, env []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return cmd.Run()
}

// SiteReport records the outcome of publishing a single site.
type SiteReport struct {
	Preflight  PreflightResult `json:"preflight"`
	DryRun     bool            `json:"dry_run"`
	DurationMs int64           `json:"duration_ms"`
	Published  bool            `json:"published"`
	Command    string          `json:"command,omitempty"`
	Error      string          `json:"error,omitempty"`
}

// BuildSSHCommand builds the exact -e ssh command string enforcing IdentitiesOnly=yes.
func BuildSSHCommand(site config.ResolvedSite) string {
	parts := []string{
		"ssh",
		"-i", shellQuote(site.KeyPath),
		"-o", "IdentitiesOnly=yes",
		"-o", "BatchMode=yes",
	}
	if site.KnownHosts != "" {
		parts = append(parts,
			"-o", "UserKnownHostsFile="+shellQuote(site.KnownHosts),
			"-o", "StrictHostKeyChecking="+site.StrictHostKeyCheck,
		)
	} else {
		parts = append(parts, "-o", "StrictHostKeyChecking="+site.StrictHostKeyCheck)
	}
	return strings.Join(parts, " ")
}

// BuildRsyncArgs builds the rrsync-safe rsync argument list for a site.
// Always uses -rltvz --omit-dir-times (never -a or -p, which fail on root-owned /srv/www/<domain>).
func BuildRsyncArgs(site config.ResolvedSite, dryRun bool) []string {
	flags := "-rltz"
	if dryRun {
		flags = "-rltzn"
	}
	args := []string{
		flags,
		"--omit-dir-times",
	}
	if site.Delete {
		args = append(args, "--delete")
		if site.MaxDelete > 0 {
			args = append(args, fmt.Sprintf("--max-delete=%d", site.MaxDelete))
		}
	}
	for _, ex := range site.Excludes {
		if ex = strings.TrimSpace(ex); ex != "" {
			args = append(args, "--exclude", ex)
		}
	}
	args = append(args,
		"-e", BuildSSHCommand(site),
		strings.TrimRight(site.SourceDir, "/")+"/",
		Target(site),
	)
	return args
}

// SanitizedEnv returns os.Environ() with SSH_AUTH_SOCK removed so OpenSSH
// cannot silently fall back to an agent identity if a deploy key fails.
func SanitizedEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, entry := range base {
		if strings.HasPrefix(entry, "SSH_AUTH_SOCK=") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// RunSite validates and publishes one site via rsync.
func RunSite(ctx context.Context, site config.ResolvedSite, opts Options) SiteReport {
	start := time.Now()
	pre := Preflight(site)
	report := SiteReport{
		Preflight: pre,
		DryRun:    opts.DryRun,
	}
	if !pre.OK {
		report.Error = pre.Error
		report.DurationMs = time.Since(start).Milliseconds()
		return report
	}

	args := BuildRsyncArgs(site, opts.DryRun)
	if opts.Verbose {
		// Include -v when verbose is requested
		args[0] = args[0] + "v"
	}
	report.Command = formatCommand("rsync", args)

	runner := opts.Runner
	if runner == nil {
		runner = execRunner{}
	}

	var outBuf, errBuf bytes.Buffer
	stdout := opts.Stdout
	if stdout == nil {
		stdout = &outBuf
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = &errBuf
	}

	env := SanitizedEnv(os.Environ())
	if err := runner.Run(ctx, "rsync", args, env, stdout, stderr); err != nil {
		errMsg := strings.TrimSpace(errBuf.String())
		if errMsg != "" {
			report.Error = fmt.Sprintf("rsync failed: %v (%s)", err, errMsg)
		} else {
			report.Error = fmt.Sprintf("rsync failed: %v", err)
		}
		report.DurationMs = time.Since(start).Milliseconds()
		return report
	}

	report.Published = true
	report.DurationMs = time.Since(start).Milliseconds()
	return report
}

func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '/' || r == '.' || r == '_' || r == '-') {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func formatCommand(bin string, args []string) string {
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, bin)
	for _, a := range args {
		quoted = append(quoted, shellQuote(a))
	}
	return strings.Join(quoted, " ")
}
