<h1>
  <img src="web/static/favicon.svg" width="32" alt="Hookcast logo"
       style="vertical-align: bottom; margin-right: 8px;" />
  Hookcast
</h1>

**Webhook fanout system.** A small, self-hosted hub that receives a
webhook on one URL and forwards it to many destinations in parallel. No
database. Single binary. State lives in a few human-readable JSON files.

<p align="center">
  <img src="interface_example.jpg" alt="Interface example" />
</p>

## Quick start

**Download a binary** from the [releases page](https://github.com/WilliamApted/Hookcast/releases)
and run it directly — no install required:

```bash
# Linux / macOS
ADMIN_PASSWORD=yourpassword ./hookcast

# Windows (PowerShell)
$env:ADMIN_PASSWORD="yourpassword"; .\hookcast.exe
```

Or build from source (requires Go 1.24+):

```bash
git clone https://github.com/WilliamApted/Hookcast
cd hookcast
ADMIN_PASSWORD=yourpassword go run ./cmd/hookcast
```

Then open **http://localhost:8080** and sign in with username `admin` and the
password you set. On first start Hookcast creates a `data/` directory next to
the binary for its JSON files — no other setup needed.

> **Tip:** set `ADMIN_USERNAME` and `ADMIN_PASSWORD` only on the very first run.
> After that, credentials are stored in `data/config.json` and those env vars
> are ignored.

## Run as a container

```bash
docker build -t hookcast .
docker run --rm -p 8080:8080 \
  -v "$PWD/data:/data" \
  -e ADMIN_PASSWORD=yourpassword \
  hookcast
```

Mount a host directory to `/data` so your configuration and failed deliveries
survive container restarts. `docker stop` triggers a graceful shutdown —
in-flight requests drain and counters flush to disk before exit.

## What it does

- Organises webhook **sources** into **projects** so one Hookcast instance can
  serve many apps.
- Each source gets a random, un-guessable ingestion URL: `POST /hook/<token>`.
- Optionally verifies an HMAC signature on inbound requests (configured per
  source). Uses the `t=...,v1=...` header format, compatible with most
  providers' HMAC webhook signing.
- Fans out to every forwarding rule for that source, in parallel.
- Optionally signs each outgoing request with a per-rule HMAC secret.
- Tracks `received` per source and `success` / `failed` per target.
- Persists **failed deliveries** to disk so they survive restarts and can be
  manually replayed or dismissed.
- Keeps the **last 25 webhooks per source in RAM** (configurable, not
  persisted) for live debugging.
- **Live flow graph** at `/graph` — a canvas-based visualisation of all
  sources, rules, and targets with animated pulse indicators when webhooks arrive.
- **Test sender** — fire a custom payload through all rules for a source
  directly from the UI without needing an external tool.
- **Health endpoint** at `GET /healthz` for uptime monitors and orchestrators.

## What it deliberately does NOT do

- Does not store every webhook body on disk — only failed deliveries are
  persisted (so they can be replayed). Successfully delivered webhooks are
  not written to disk.
- Does not replay on a schedule — failed deliveries are retried manually by
  the operator, not automatically retried in the background.
- Does not scale horizontally — one process owns the data files.
- Does not support multi-user auth — there is a single admin. Projects are an
  organisational tool, not an access boundary.

## Environment variables

| Variable | Default | Notes |
|----------|---------|-------|
| `ADDR` | `:8080` | HTTP listen address |
| `DATA_DIR` | `./data` | Where the JSON files live; mount as a volume in production |
| `BUFFER_SIZE` | `25` | Per-source in-RAM webhook entries; `0` disables |
| `FAILED_MAX_MB` | `50` | Max size of `failed.json` before oldest entries are trimmed; `0` = no limit |
| `REPLAY_MIN_INTERVAL` | `5` | Minimum seconds between manual replays of the same rule; `0` = no limit |
| `SECURE_COOKIE` | `false` | Set to `true` when serving over HTTPS |
| `PUBLIC_BASE_URL` | _(empty)_ | Override the URL prefix shown in the UI |
| `ADMIN_USERNAME` | `admin` | Used only on first start |
| `ADMIN_PASSWORD` | `admin` | Used only on first start |

## Sending a webhook

Create a source in the UI and copy the endpoint URL it shows you. Then:

```bash
curl -X POST https://your-host/hook/<token> \
  -H 'Content-Type: application/json' \
  -d '{"event":"order.created","id":"ord_123"}'
```

If the source has a verify secret configured, include the matching HMAC
signature header (your webhook provider usually generates this automatically).
If the token leaks, hit **Rotate token** on the source detail page — the old
URL stops working immediately.

## Changing the admin password

There is no in-app UI for this. Stop the process, delete `data/config.json`,
and restart with the new password — all other data files are untouched:

```bash
# Linux / macOS
rm data/config.json
ADMIN_PASSWORD='newpassword' ./hookcast
```

```powershell
# Windows (PowerShell)
Remove-Item data\config.json
$env:ADMIN_PASSWORD="newpassword"; .\hookcast.exe
```

```bash
# Docker
docker stop <container>
rm -f data/config.json
docker run --rm -p 8080:8080 -v "$PWD/data:/data" \
  -e ADMIN_PASSWORD=newpassword hookcast
```

## License

Apache License 2.0
