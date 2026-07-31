# Homestead Agent: Installation and Testing Guide

**Status:** Covers Milestone 1 (Agent Skeleton, Configuration Loading, and Provider Interfaces), Milestone 2 (Git Config Provider and Manifest Parsing), and Milestone 3 (Local Health/Status Endpoint). Updated as later milestones land.

**Audience:** Whoever is installing the agent binary on the real home lab host and verifying each milestone's acceptance criteria.

---

## 1. Prerequisites

- A Linux host with `git` and `docker` installed and on `PATH`.
- A user account with `sudo` access for setup.
- Go 1.23+ on the machine building the binary (this can be your dev machine; the agent is a single static binary and doesn't need Go installed on the server).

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

state_store:
  type: postgres

log_level: info

health:
  bind_address: 127.0.0.1
  port: 9090
EOF
```

Every field under `config_provider.git` is required as of Milestone 1's validation (`repo_url`, `local_path`, `ssh_key_path`). `poll_interval` defaults to `60s` if omitted.

`health.bind_address` and `health.port` are shown explicitly here but are also the defaults if the `health:` block is omitted entirely. As of Milestone 3, `health.bind_address` is validated and **must** be a loopback address (`127.0.0.1` or `::1`); anything else is rejected at startup, since the `/health` and `/status` endpoints are unauthenticated by design.

---

## 7. Write bootstrap credentials

`INFISICAL_CLIENT_ID`, `INFISICAL_CLIENT_SECRET`, and `POSTGRES_DSN` are validated for presence (not yet consumed until Milestones 5 and 4), so any non-empty placeholder values work for now:

```bash
sudo tee /etc/homestead/secrets.env <<'EOF'
INFISICAL_CLIENT_ID=placeholder
INFISICAL_CLIENT_SECRET=placeholder
POSTGRES_DSN=postgres://homestead:placeholder@localhost:5432/homestead?sslmode=disable
EOF
sudo chown root:homestead /etc/homestead/secrets.env
sudo chmod 640 /etc/homestead/secrets.env
```

---

## 8. Install and start the systemd unit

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

## 9. Testing the Milestone 1 acceptance criteria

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

## 10. Testing the Milestone 2 acceptance criteria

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

## 11. Testing the Milestone 3 acceptance criteria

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

Expect `200`-shaped JSON like:

```json
{"status":"ok","config_provider":{"reachable":true,"last_poll_at":"2026-07-31T11:10:58Z","last_manifest_hash":"da87d16c..."}}
```

`last_poll_at` is the timestamp of the last **successful** poll specifically, not merely the last attempt, so it should stay roughly within one `poll_interval` of "now" while the config provider is healthy.

**Readiness endpoint, unreachable remote (`503`):**

Temporarily revoke the agent's deploy key on the config repo (GitHub: Settings -> Deploy keys -> Delete), or otherwise cut off network access to the remote, then wait past a couple of poll intervals:

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:9090/status
curl -s http://127.0.0.1:9090/status
```

Expect `503` with:

```json
{"status":"degraded","config_provider":{"reachable":false,"last_poll_at":"<time of the last successful poll, not advancing>","last_manifest_hash":"<unchanged>"}}
```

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

### General pattern

Any "permission denied" or "no such file" error from the agent naming a path under `/etc/homestead` or `/var/lib/homestead` is almost always an ownership problem, not a configuration problem: confirm the path is owned by (or writable/readable by) the `homestead` user the systemd unit runs as, not root.
