# outpost-publish

A small Go CLI for safely publishing static site build directories (`out/<site>/`) to an `rrsync`-jailed static edge host over SSH + `rsync`.

Built to extract duplicated, error-prone `rsync` boilerplate out of individual static site generators so generators only write files to `out/` and never hold SSH keys or edge routing logic.

## Safety Invariants Enforced

1. **Key-routing isolation (`IdentitiesOnly=yes` + stripped `SSH_AUTH_SOCK`):**
   On an `rrsync` edge host, the incoming SSH key determines which `/srv/www/<domain>` directory `rsync` writes into. `outpost-publish` stats the configured key file before running, enforces `0600`/`0400` permissions by default, passes `-o IdentitiesOnly=yes`, and clears `SSH_AUTH_SOCK` so OpenSSH can never silently fall back to another key and wipe the wrong site.
2. **Fail-closed content floors before `--delete`:**
   Refuses to invoke `rsync` if the source directory is missing, has fewer than `min_files` non-excluded files, falls below `min_bytes`, or lacks a non-empty `index.html` (unless `require_index: false`).
3. **`rrsync`-safe flags:**
   Always invokes `rsync -rltz --omit-dir-times` (never `-a` or `-p`, which exit 23 when the remote site root is owned by `root:webdeploy`) with `--delete` and `--max-delete=<N>`.

## CLI Usage

```sh
# List configured sites and resolved paths/keys/targets
outpost-publish list --config sites.yaml

# Run pre-flight checks only (no network/rsync)
outpost-publish check --config sites.yaml --all

# Dry-run one site
outpost-publish publish --config sites.yaml --dry-run --verbose tools.lmorchard.com

# Publish all enabled sites sequentially with a lockfile
outpost-publish publish --config sites.yaml --all --lock /tmp/outpost-publish.lock
```

### Environment Variables

CLI flags take precedence over environment variables (and `.env` fallback):

- `OUTPOST_PUBLISH_CONFIG` (default: `sites.yaml`)
- `OUTPOST_PUBLISH_OUT_DIR` (default: `/out`)
- `OUTPOST_PUBLISH_KEYS_DIR` (default: `/keys`)
- `OUTPOST_PUBLISH_KNOWN_HOSTS`
- `OUTPOST_PUBLISH_HOST`
- `OUTPOST_PUBLISH_USER` (default: `webdeploy`)
- `OUTPOST_PUBLISH_LOCK`
- `OUTPOST_PUBLISH_LOCK_WAIT` (default: `5m`; `0` fails immediately)

## Container Usage

```sh
docker build -t outpost-publish .
docker run --rm \
  -v /path/to/out:/out:ro \
  -v /path/to/keys:/keys:ro \
  -v /path/to/sites.yaml:/config/sites.yaml:ro \
  outpost-publish publish --all
```

## Development

```sh
make check   # gofmt, go vet, go test
make build
```
