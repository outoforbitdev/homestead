# Homestead Agent: Installation and Testing Guide

**Status:** Covers Milestone 1 (Agent Skeleton, Configuration Loading, and Provider Interfaces), Milestone 2 (Git Config Provider and Manifest Parsing), Milestone 3 (Local Health/Status Endpoint), Milestone 4 (State Store, PostgreSQL, Manually Provisioned), and Milestone 5 (Secret Provider, Infisical). Updated as later milestones land.

**Audience:** Whoever is installing the agent binary on the real home lab host and verifying each milestone's acceptance criteria.

---

## 1. Prerequisites

- A Linux host with `git` and `docker` installed and on `PATH`.
- A user account with `sudo` access for setup.
- Go 1.24+ on the machine building the binary (this can be your dev machine; the agent is a single static binary and doesn't need Go installed on the server). Milestone 4 raised this from 1.23, since `golang-migrate` (used for schema migrations) itself requires 1.24.0 minimum.
- As of Milestone 4, a PostgreSQL instance the agent can reach via `POSTGRES_DSN`. Phase 1 provisions this manually (Section 7 below); the agent bootstrapping its own Postgres container is Milestone 11.
- As of Milestone 5, a reachable Infisical instance (self-hosted or Infisical Cloud) with a Machine Identity configured for Universal Auth, and a project/environment containing whatever secrets your services need. See Section 8 for wiring the credentials in.

Check the server's CPU architecture before building, since the binary must be cross-compiled to match:

```bash
uname -m
```

| `uname -m` output | Go `GOARCH` |
|---|---|
| `x86_64` | `amd64` |
| `aarch64` / `arm64` | `arm64` |
| `armv7l` | `arm` |

---

## 2. Build the binary

From the `homestead` repo, on your dev machine:

```bash
cd /path/to/homestead
GOOS=linux GOARCH=<amd64-or-arm64> go build -o homestead-agent ./cmd/agent
```

Copy it to the server:

```bash
scp homestead-agent youruser@server:/tmp/
```

---

## 3. Create the service user and directories

On the server:

```bash
sudo useradd --system --no-create-home --shell /usr/sbin/nologin homestead
sudo usermod -aG docker homestead

sudo mkdir -p /etc/homestead/ssh /var/lib/homestead/config
sudo chown -R homestead:homestead /var/lib/homestead
```

**Ownership matters here.** The systemd unit runs the agent as the unprivileged `homestead` user (`User=homestead`), not root. Every path the agent reads or writes, the local git clone directory, the SSH key, must be owned by (or readable/writable by) `homestead`, not just `root`. Getting this wrong is the most common install-time failure (see Troubleshooting below).

---

## 4. Install the binary

```bash
sudo mv /tmp/homestead-agent /usr/local/bin/homestead-agent
sudo chmod 755 /usr/local/bin/homestead-agent
```

`chmod 755` is required, not optional. A file copied via `scp`/`mv` frequently loses its execute bit, and systemd will fail with a `203/EXEC` error (see Troubleshooting) if the binary isn't executable.

---

## 5. Generate and install the SSH deploy key

Milestone 2 onward, the agent authenticates to the config repo over SSH.

```bash
sudo -u homestead ssh-keygen -t ed25519 -N "" -f /etc/homestead/ssh/id_ed25519 -C "homestead-agent"
sudo chmod 600 /etc/homestead/ssh/id_ed25519
```

Running `ssh-keygen` as `sudo -u homestead` (rather than plain `sudo`) means the key files are already owned by `homestead`, avoiding a separate `chown` step. If you generated the key as root instead, fix ownership explicitly:

```bash
sudo chown homestead:homestead /etc/homestead/ssh/id_ed25519 /etc/homestead/ssh/id_ed25519.pub
```

Print the public key and add it as a **read-only deploy key** on the config repo (GitHub: Settings -> Deploy keys -> Add deploy key):

```bash
sudo cat /etc/homestead/ssh/id_ed25519.pub
```

---

## 6. Write `agent.yml`

```bash
sudo tee /etc/homestead/agent.yml <<'EOF'
config_provider:
  type: git
  git:
    repo_url: git@github.com:outoforbitdev/config-applications.git
    branch: main
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
    poll_interval: 60s

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
    environment: prod

state_store:
  type: postgres

log_level: info

health:
  bind_address: 127.0.0.1
  port: 9090
EOF
```

Every field under `config_provider.git` is required as of Milestone 1's validation (`repo_url`, `local_path`, `ssh_key_path`). `poll_interval` defaults to `60s` if omitted.

`secret_provider.infisical.environment` is new in Milestone 5, defaulting to `prod` if omitted. Set it to whatever environment slug your Infisical project actually uses (e.g. `staging`, `dev`). Real Machine Identity credentials are required as of Milestone 5, see Section 8.

`health.bind_address` and `health.port` are shown explicitly here but are also the defaults if the `health:` block is omitted entirely. As of Milestone 3, `health.bind_address` is validated and **must** be a loopback address (`127.0.0.1` or `::1`); anything else is rejected at startup, since the `/health` and `/status` endpoints are unauthenticated by design.

---

## 7. Provision PostgreSQL (manual, Milestone 4)

Milestone 4 is deliberately "manually provisioned": the agent runs its own schema migrations and connects to whatever Postgres it's pointed at via `POSTGRES_DSN`, but standing up that Postgres instance itself is still an operator step in Phase 1 (the agent bootstrapping its own Postgres container is Milestone 11). The simplest option for a single-host home lab is a plain `docker run`, kept alive independently of the `homestead` systemd unit:

```bash
sudo mkdir -p /var/lib/homestead/postgres
docker run -d --name homestead-postgres \
  --restart unless-stopped \
  -e POSTGRES_PASSWORD='<choose a real password>' \
  -e POSTGRES_USER=homestead \
  -e POSTGRES_DB=homestead \
  -p 127.0.0.1:5432:5432 \
  -v /var/lib/homestead/postgres:/var/lib/postgresql/data \
  postgres:16
```

Bind to `127.0.0.1` only, same rationale as the health endpoint: nothing needs to reach Postgres from off-host. The volume mount makes the data survive a container restart or `docker rm`/re-`run`.

You do **not** need to create the schema, the `deployments`/`pipeline_events`/`service_state`/`backup_records` tables, or the `homestead_portal` role yourself. The agent applies all of that automatically on startup via embedded migrations, and re-running them on every restart is safe (idempotent). If you're curious, you can verify with `psql` after the agent has started once:

```bash
docker exec -it homestead-postgres psql -U homestead -d homestead -c '\dt'
```

---

## 8. Write bootstrap credentials

As of Milestone 5, `INFISICAL_CLIENT_ID` and `INFISICAL_CLIENT_SECRET` must be the real Client ID and Client Secret of an Infisical Machine Identity with Universal Auth enabled (previously, any non-empty placeholder satisfied the startup presence check; now the agent actually authenticates with these values). `POSTGRES_DSN` is real as of Milestone 4, unchanged: point it at the Postgres instance from Section 7, using the same user/password/database you set there.

```bash
sudo tee /etc/homestead/secrets.env <<'EOF'
INFISICAL_CLIENT_ID=<your Machine Identity's Client ID>
INFISICAL_CLIENT_SECRET=<your Machine Identity's Client Secret>
POSTGRES_DSN=postgres://homestead:<the password you chose in Section 7>@127.0.0.1:5432/homestead?sslmode=disable
EOF
sudo chown root:homestead /etc/homestead/secrets.env
sudo chmod 640 /etc/homestead/secrets.env
```

`POSTGRES_DSN` must be a `postgres://` (or `postgresql://`) URL. The agent's migration step explicitly rejects other DSN forms (e.g. libpq's `host=... password=...` keyword/value style) at startup with a descriptive, credential-free error, rather than risk mishandling an unrecognized format.

**Optional: temporary debug secret fetch.** Milestone 5 added a temporary, env-var-gated debug hook that fetches a named set of secrets on every poll and logs only how many were retrieved, never the values themselves. It's meant to be deleted once Milestone 7's deployment pipeline calls `GetSecrets` for real; leave both variables unset for normal operation. To exercise it (see Section 14), add two more lines to `secrets.env`:

```
HOMESTEAD_DEBUG_SECRET_PROJECT=<an Infisical project ID>
HOMESTEAD_DEBUG_SECRET_KEYS=<comma-separated key names, e.g. API_KEY,DB_PASSWORD>
```

---

## 9. Install and start the systemd unit

```bash
sudo cp /path/to/homestead/deploy/systemd/homestead.service /etc/systemd/system/homestead.service
sudo systemd-analyze verify /etc/systemd/system/homestead.service   # should print nothing
sudo systemctl daemon-reload
sudo systemctl enable --now homestead
sudo systemctl status homestead
sudo journalctl -u homestead -f
```

A healthy startup, once the config repo's `manifest.yml` is valid, looks like:

```
homestead: agent starting (log_level=info, config_provider=git, secret_provider=infisical, state_store=postgres)
homestead: manifest changed: <sha>, N stacks, M clusters
homestead: agent running
homestead: manifest unchanged   (repeating every poll_interval)
```

---

## 10. Testing the Milestone 1 acceptance criteria

**Broken config (missing required field):**

```bash
sudo sed -i '/repo_url/d' /etc/homestead/agent.yml
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect a specific line such as `config_provider.git.repo_url is required`, not a stack trace. Restore the field afterward.

**Missing bootstrap env var:**

```bash
sudo sed -i '/POSTGRES_DSN/d' /etc/homestead/secrets.env
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect `missing required bootstrap environment variable(s): POSTGRES_DSN`. Restore it afterward.

**Missing tool:** temporarily rename `docker` off `PATH` (or test in an environment without it) and confirm the agent reports `required tool(s) not found on PATH: docker` rather than crashing.

**Clean run:** with everything restored, `systemctl status homestead` should show `active (running)`, and `systemctl stop homestead` should exit cleanly (the shutdown log line, exit code 0) rather than timing out into a `SIGKILL`.

---

## 11. Testing the Milestone 2 acceptance criteria

**Detecting a real manifest change:** edit `manifest.yml` in the config repo (any field), commit, and push. Within one `poll_interval`, confirm the journal shows a new `manifest changed: <sha>, N stacks, M clusters` line with the new commit SHA.

**Detecting an invalid manifest without crashing:** push a commit that points a stack's `compose:` field at a file that doesn't exist:

```bash
sudo journalctl -u homestead -f
```

Expect a line like:

```
homestead: manifest_validation_failed: stacks[myapp]: compose file "stacks/does-not-exist.yml" not found: ...
```

Confirm `systemctl status homestead` still shows `active (running)`, since the agent should keep polling on the last valid manifest, not crash. Push a fix and confirm the next poll picks it up (`manifest changed: <new-sha>, ...`).

**Dependency validation failure (fatal, by design):** temporarily point `ssh_key_path` at a nonexistent file and restart:

```bash
sudo sed -i 's#/etc/homestead/ssh/id_ed25519#/etc/homestead/ssh/does-not-exist#' /etc/homestead/agent.yml
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect the agent to fail to start with a descriptive error naming the missing key file, not a stack trace. This is a deliberate difference from a bad manifest: SSH key, local path, and remote reachability problems are checked once at startup and are treated as fatal, since deployment can't safely proceed at all without them. Restore the correct path afterward.

---

## 12. Testing the Milestone 3 acceptance criteria

**Liveness endpoint:**

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:9090/health
curl -s http://127.0.0.1:9090/health
```

Expect `200` and the plain body `ok`. This should return `200` regardless of whether the config provider is currently reachable; `/health` never reflects dependency state.

**Readiness endpoint, healthy state:**

```bash
curl -s http://127.0.0.1:9090/status
```

Expect `200`-shaped JSON like (as of Milestone 4, `state_store` is also present alongside `config_provider`, and as of Milestone 5, so is `secret_provider`; see Section 13 and Section 14 for testing those fields specifically):

```json
{"status":"ok","config_provider":{"reachable":true,"last_poll_at":"2026-07-31T11:10:58Z","last_manifest_hash":"da87d16c..."},"state_store":{"reachable":true,"last_poll_at":"2026-07-31T11:10:59Z"},"secret_provider":{"reachable":true,"last_poll_at":"2026-07-31T11:10:59Z"}}
```

`config_provider.last_poll_at` is the timestamp of the last **successful** poll specifically, not merely the last attempt, so it should stay roughly within one `poll_interval` of "now" while the config provider is healthy. `state_store.last_poll_at` and `secret_provider.last_poll_at` both work differently: they're checked live on every `/status` request (a cheap database ping, and a fresh Infisical login respectively), not tied to a periodic poll, so they always read close to "now" regardless of whether the dependency is reachable. In particular, `secret_provider`'s check deliberately performs a brand-new Infisical authentication on every request rather than reusing a cached token, so a real outage is reflected immediately rather than being masked by a token obtained before the outage started.

**Readiness endpoint, unreachable remote (`503`):**

Temporarily revoke the agent's deploy key on the config repo (GitHub: Settings -> Deploy keys -> Delete), or otherwise cut off network access to the remote, then wait past a couple of poll intervals:

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:9090/status
curl -s http://127.0.0.1:9090/status
```

Expect `503` with:

```json
{"status":"degraded","config_provider":{"reachable":false,"last_poll_at":"<time of the last successful poll, not advancing>","last_manifest_hash":"<unchanged>"},"state_store":{"reachable":true,"last_poll_at":"<near now>"},"secret_provider":{"reachable":true,"last_poll_at":"<near now>"}}
```

(`state_store` and `secret_provider` stay healthy in this test since only the config provider's remote was cut off; `status` goes to `"degraded"` and the HTTP code to `503` if **any one** of the three dependencies is unreachable, not just when all are.)

Confirm two things: `systemctl status homestead` still shows `active (running)` (a `GitOperationError` is recoverable, not fatal), and `last_poll_at` in the JSON is **not** advancing on each subsequent check, since it should only update on a successful poll. Restore the deploy key or network access afterward and confirm `/status` returns to `200`/`"reachable":true` within one poll interval.

**Bind address validation (new in Milestone 3):**

```bash
sudo sed -i 's/bind_address: 127.0.0.1/bind_address: 0.0.0.0/' /etc/homestead/agent.yml
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect the agent to fail to start with an error naming `health.bind_address` and mentioning that it must be a loopback address, not a stack trace, and not a silently-started server listening on all interfaces. Restore `127.0.0.1` afterward:

```bash
sudo sed -i 's/bind_address: 0.0.0.0/bind_address: 127.0.0.1/' /etc/homestead/agent.yml
sudo systemctl restart homestead
```

Also confirm an out-of-range port is rejected the same way:

```bash
sudo sed -i 's/port: 9090/port: 0/' /etc/homestead/agent.yml
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect an error naming `health.port`. Restore `port: 9090` afterward.

---

## 13. Testing the Milestone 4 acceptance criteria

**Pipeline events accumulate as the agent polls:**

```bash
docker exec -it homestead-postgres psql -U homestead -d homestead -c \
  "SELECT event_type, deployment_id, message, occurred_at FROM pipeline_events ORDER BY occurred_at DESC LIMIT 10;"
```

At this milestone the only writer is `manifest_validation_failed` (deployment-triggered events start in later milestones), so this table stays empty during normal healthy operation. That's expected; the next test is where it gets exercised.

**Invalid manifest produces a durable event, not just a log line:**

Push a commit that points a stack's `compose:` field at a file that doesn't exist (same setup as Section 11's Milestone 2 test), then re-run the query above. Expect exactly one new row: `event_type = manifest_validation_failed`, `deployment_id` is `NULL` (blank in `psql`'s default output), and `message` contains the same `compose file "..." not found` text the journal shows. Confirm it does **not** grow a new row on every subsequent poll while the manifest stays broken (Milestone 4's final review caught and fixed exactly this: the agent deduplicates repeated identical failures, only recording a new row when the failure signature actually changes, for example when it's fixed and then a different or the same failure recurs later).

**State store readiness in `/status`:**

```bash
curl -s http://127.0.0.1:9090/status
```

Expect `"state_store":{"reachable":true,"last_poll_at":"<near now>"}` alongside `config_provider` (see Section 12 for the full JSON shape).

**Killing Postgres degrades `/status` without crashing the agent:**

```bash
docker stop homestead-postgres
sleep 2
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:9090/status
curl -s http://127.0.0.1:9090/status
```

Expect `503` with `"state_store":{"reachable":false,...}`. Confirm `systemctl status homestead` still shows `active (running)`, since a state store outage degrades readiness only, it doesn't crash the agent. Restart Postgres and confirm recovery within a few seconds (state store reachability is checked live on every request, not on a periodic poll, so there's no "wait one poll interval" delay here):

```bash
docker start homestead-postgres
sleep 2
curl -s http://127.0.0.1:9090/status
```

**Postgres unreachable at startup (fatal, by design):**

```bash
docker stop homestead-postgres
sudo systemctl restart homestead
sudo journalctl -u homestead -n 20 --no-pager
```

Expect the agent to fail to start with a descriptive `state store unreachable` error, not a stack trace, and not a silent hang. This mirrors Section 11's SSH-key dependency check: startup connectivity to a required dependency is fatal, since the agent can't safely proceed without it. Restart Postgres and confirm a normal startup:

```bash
docker start homestead-postgres
sleep 2
sudo systemctl restart homestead
sudo journalctl -u homestead -n 10 --no-pager
```

---

## 14. Testing the Milestone 5 acceptance criteria

**Real secret fetch via the temporary debug hook:**

With `HOMESTEAD_DEBUG_SECRET_PROJECT` and `HOMESTEAD_DEBUG_SECRET_KEYS` set in `/etc/homestead/secrets.env` (Section 8) to a real project ID and a comma-separated list of keys that actually exist in it:

```bash
sudo systemctl restart homestead
sudo journalctl -u homestead -f
```

Expect a line like:

```
homestead: debug_secret_fetch: retrieved 2/2 secret(s) for project <your-project-id>
```

Confirm the actual secret values never appear anywhere in the journal, only the counts and the project ID. If a key name is misspelled or doesn't exist in the project, expect `debug_secret_fetch_failed: ... has no secret named "..."` instead, with the agent continuing to run rather than crashing.

**Readiness endpoint reflects secret provider reachability:**

```bash
curl -s http://127.0.0.1:9090/status
```

Expect `secret_provider` present alongside `config_provider` and `state_store` (see Section 12 for the full JSON shape).

**Secret provider becoming unreachable degrades `/status` without crashing the agent:**

Temporarily point `secret_provider.infisical.url` at something unreachable, or revoke the Machine Identity's credentials in Infisical:

```bash
sudo sed -i 's#url: https://infisical.mylab.com#url: https://127.0.0.1:1#' /etc/homestead/agent.yml
sudo systemctl restart homestead
sleep 2
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:9090/status
curl -s http://127.0.0.1:9090/status
```

Expect `503` with `"secret_provider":{"reachable":false,...}`. Confirm `systemctl status homestead` still shows `active (running)`, since a secret provider outage degrades readiness only. Restore the real URL afterward and confirm `/status` returns to `200`/`"reachable":true` on the very next request (unlike `config_provider`, this check is live on every request, not tied to a poll interval, so recovery is immediate, not "wait one poll interval"):

```bash
sudo sed -i 's#url: https://127.0.0.1:1#url: https://infisical.mylab.com#' /etc/homestead/agent.yml
sudo systemctl restart homestead
sleep 2
curl -s http://127.0.0.1:9090/status
```

**Token refresh past expiry:**

This confirms the agent re-authenticates rather than silently reusing a token past its lifetime. In Infisical, find the Machine Identity's Universal Auth settings and temporarily lower its access token TTL to something short (e.g. 60 seconds). With `HOMESTEAD_DEBUG_SECRET_PROJECT`/`HOMESTEAD_DEBUG_SECRET_KEYS` set (as in the first test above) and a short `poll_interval` (e.g. `10s`) in `agent.yml`:

```bash
sudo systemctl restart homestead
sudo journalctl -u homestead -f
```

Watch for several minutes, well past the token's TTL. Expect `debug_secret_fetch: retrieved ...` lines to keep succeeding continuously, proving the cached token is actually being refreshed before it expires rather than being reused past its lifetime and starting to fail. Revert the Machine Identity's token TTL to its normal value afterward.

---

## Troubleshooting

These are real failures encountered during install, kept here since they're likely to recur on a fresh host.

### `systemd[1]: homestead.service: Main process exited, code=exited, status=203/EXEC`

This means systemd could not execute the binary at all (this is not the program's own error handling, the process never started). Check, in order:

1. **Execute permission.** `ls -la /usr/local/bin/homestead-agent` should show `-rwxr-xr-x` or similar. A file copied via `scp`/`mv` commonly loses its execute bit. Fix: `sudo chmod 755 /usr/local/bin/homestead-agent`.
2. **Architecture mismatch.** `file /usr/local/bin/homestead-agent` shows the binary's target architecture; compare against `uname -m` on the server (see the table in Section 1). If they don't match, rebuild with the correct `GOARCH` and re-copy.
3. **Wrong path or the copy silently failed.** Confirm the file actually exists at the exact path named in `ExecStart` in `homestead.service`.

### `homestead: local clone path /var/lib/homestead/config is not writable: ... permission denied`

The agent runs as the unprivileged `homestead` user, but the clone directory is owned by someone else (commonly `root`, if it was created with plain `sudo mkdir` rather than as part of Section 3 above). Fix:

```bash
sudo chown -R homestead:homestead /var/lib/homestead/config
```

The same class of problem shows up for the SSH key if it was generated as root instead of `sudo -u homestead`: check `ls -la /etc/homestead/ssh/` and `chown` it to `homestead:homestead` if needed.

### `homestead: state store: preparing migration DSN: ...` or `POSTGRES_DSN must be a postgres:// URL`

`POSTGRES_DSN` isn't in the `postgres://` (or `postgresql://`) URL form the agent's migration step requires; a libpq keyword/value DSN (`host=... user=... password=...`) or a typo'd scheme will trigger this. Fix `POSTGRES_DSN` in `/etc/homestead/secrets.env` to match the form shown in Section 8, then `sudo systemctl restart homestead`. The agent deliberately keeps this error message free of the actual DSN value, since it contains a password; if you need to double check the value, read it directly from `secrets.env`, don't expect it echoed in the journal.

### `Dirty database version 1. ... Fix and force version` on startup

This means a previous migration attempt failed partway through and golang-migrate marked the schema version dirty, refusing to proceed automatically (a safety measure against silently re-running a half-applied migration). This is uncommon, since the agent's migrations are written to be safely re-runnable, but if it happens: connect with `psql` and inspect the `schema_migrations` table (`SELECT * FROM schema_migrations;`) to see which version is marked dirty, manually verify the schema's actual state matches what that migration should have produced, and if so, clear the dirty flag (`UPDATE schema_migrations SET dirty = false;`) before restarting the agent. If the schema doesn't match, you likely need to manually complete or roll back the specific statement that failed; the migration SQL lives in `internal/providers/state/postgres/migrations/` in the `homestead` repo for reference.

### `homestead: infisical: authenticating: infisical: login failed: status 401: ...`

The `INFISICAL_CLIENT_ID`/`INFISICAL_CLIENT_SECRET` pair in `/etc/homestead/secrets.env` doesn't match a valid, enabled Machine Identity with Universal Auth in the target Infisical instance, or the Machine Identity's credentials were rotated/revoked. Confirm the values against the Machine Identity's Universal Auth settings in Infisical (Client ID and Client Secret are shown there, not derived from anything else), fix `secrets.env`, and `sudo systemctl restart homestead`. This also surfaces as `secret_provider.reachable: false` in `/status` and, if the debug hook is enabled, as `debug_secret_fetch_failed: ...` in the journal.

### `homestead: debug_secret_fetch_failed: ... has no secret named "..."`

`HOMESTEAD_DEBUG_SECRET_KEYS` names a key that doesn't exist in the Infisical project/environment named by `HOMESTEAD_DEBUG_SECRET_PROJECT` and `agent.yml`'s `secret_provider.infisical.environment`. Double-check the key name's exact spelling and case in the Infisical UI, and confirm you're looking at the same environment (`prod` by default) the agent is configured for.

### General pattern

Any "permission denied" or "no such file" error from the agent naming a path under `/etc/homestead` or `/var/lib/homestead` is almost always an ownership problem, not a configuration problem: confirm the path is owned by (or writable/readable by) the `homestead` user the systemd unit runs as, not root.
