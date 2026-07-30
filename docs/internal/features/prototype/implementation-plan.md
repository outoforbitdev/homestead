# Homestead Agent — Phase 1 Implementation Plan

> **For agentic workers:** This is a milestone roadmap, not a task-by-task TDD plan. Each milestone below is scoped to be independently implementable and independently testable in production. Before implementing a milestone, use **superpowers:writing-plans** to generate a detailed, bite-sized TDD task plan for that milestone specifically, then use **superpowers:subagent-driven-development** (recommended) or **superpowers:executing-plans** to execute it. Do not attempt to execute this document's milestones directly — each one needs its own detailed plan first.

**Goal:** Sequence Phase 1 of the Homestead agent (Section 17 of `technical-design.md`) so that the running system becomes testable in production as early as possible, with each milestone adding one coherent, verifiable capability on top of the last.

**Architecture:** Follow `technical-design.md` throughout — this document sequences *when* each piece gets built, not *how*. Every milestone below cites the design doc sections it implements; consult those sections for the authoritative behavior, schema, and interface definitions.

**Tech Stack:** Go (agent binary), PostgreSQL (state store + database clusters), Docker Swarm (`docker stack deploy` CLI for Phase 1), Infisical (secrets), `golang-migrate` (schema migrations), `robfig/cron` (backup scheduling), `pgx/v5/pgxpool` (Postgres driver), systemd (process supervision).

## Global Constraints

- Package layout follows `technical-design.md` Section 4.5 (`cmd/agent`, `internal/agent`, `internal/config`, `internal/manifest`, `internal/deployment`, `internal/backup`, `internal/docker`, `internal/network`, `internal/providers/{config,secret,state}`).
- Provider interfaces (`ConfigProvider`, `SecretProvider`, `StateStore`, `LogStore`) are defined once in `internal/providers/*/[interface].go` per Section 5.1 and never modified to leak implementation details — the agent core only ever depends on the interface.
- No secret value is ever written to disk, to the state store, or to a log line, at any point in any milestone (Section 15.4). This constraint applies retroactively to every milestone below, not just the ones that introduce secret handling.
- Every subprocess invocation (`git`, `docker`) uses `exec.CommandContext` with an explicit context and explicit argument slices — never a shell-interpolated command string (Section 18.14's rejected shell-injection surface applies to all subprocess calls, not just `docker stack deploy`).
- Bootstrap credentials (Section 5.3) are the only credentials ever read directly from the OS environment; every other credential flows through a provider interface.
- Follow this repo's global conventions: well-documented and well-modularized code, conventional commit messages, tests added for new code, linters and tests run (and passing) after every change — per this project's `AGENTS.md`.
- Go module and dependency versions, and the exact Infisical/Docker Swarm API client libraries, are an implementation-time decision for whoever writes the per-milestone TDD plan — not fixed by this document.

---

## Sequencing Rationale

The order below optimizes for one thing: **the shortest path to a version of the agent running on the real host, doing something real and observable, that the next milestone can build on without rework.** Three deliberate ordering choices follow from that:

1. **State store comes before deployment**, using a manually-started PostgreSQL container rather than waiting for the agent to bootstrap its own (Section 8.1's decided behavior). Agent-bootstrapped hosting depends on `docker stack deploy` working, which doesn't exist yet this early — so Milestone 4 stands up the state store the same way Section 8.1's rejected "Option C: separate bootstrap script" describes, and Milestone 11 replaces that manual step with the real agent-bootstrapped behavior once deployment exists. This is a sequencing choice, not a design change — Section 8.1's decision (agent-bootstrapped) is still the target end state.
2. **Application stacks (Milestone 7) come before database clusters (Milestones 8–10)**, matching your own example. A stack with no database dependency is deployable with strictly fewer moving parts (no cluster provisioning, no per-consumer credentials, no generated network overlay), so it validates the whole deploy pipeline — polling, secrets, `docker stack deploy`, retry, state recording — before database complexity is layered on top.
3. **Backups (Milestone 10) come after database clusters are deployable, not alongside them.** A cluster that can be provisioned and connected to is independently useful and testable before it can also be backed up; bundling backup into cluster provisioning would make Milestone 8/9 non-shippable until the backup container (a whole separate piece of infrastructure) also exists.

Everything in this plan is Phase 1 scope (Section 17). Phase 2 (frontend portal), Phase 3 (log collection), Phase 4 (metrics), and Phase 5 (multi-machine) are out of scope here and get their own roadmap when Phase 1 is done.

---

## Milestone 0: Config Repository Bootstrap (not agent code)

**Goal:** Stand up the actual config repo the agent will poll for every subsequent milestone.

**Depends on:** Nothing. This is a prerequisite, not agent code — do this first regardless of agent progress.

**Design doc sections:** 9.1 (repository layout), 9.5 (review policy and CODEOWNERS).

**Work:**
- Create the config repo with `manifest.yml` at its root and the `stacks/prod/` / `stacks/dev/` split.
- Configure `CODEOWNERS` and branch protection ("Require review from Code Owners" + "Require a pull request before merging", direct pushes to `main` disallowed) per Section 9.5.
- Generate the Ed25519 deploy key pair for the agent's Git provider (Section 6.2) and add the public key as a read-only deploy key on the repo.

**Acceptance criteria:** A human (not the agent) can clone the repo, confirm `git log` shows the deploy key can `git ls-remote` successfully, and confirm a test PR touching `manifest.yml` requires review while a test PR touching only `stacks/dev/*.yml` does not.

---

## Milestone 1: Agent Skeleton, Configuration Loading, and Provider Interfaces

**Goal:** A binary that starts, loads and validates its own configuration, and exits cleanly with a descriptive error on any misconfiguration — with the provider interfaces defined so every later milestone has a stable contract to implement against.

**Depends on:** Nothing.

**Design doc sections:** 4.1–4.3 (language/runtime, process model, agent config), 4.4 steps 1–3 (config load, env var validation, tool presence checks — git/docker checks are added incrementally as those milestones land, not both at once here), 4.5 (package structure), 5.1–5.3 (provider interfaces, provider selection factory, bootstrap credentials), 15.1 (bootstrap credential handling), 15.2 (baseline systemd unit — full hardening directives deferred to Milestone 12).

**Primary packages:** `cmd/agent`, `internal/config`, `internal/providers/{config,secret,state}/provider.go` (interfaces only — no implementations yet), `internal/providers/log/provider.go` (`LogStore` interface, stubbed — Phase 3).

**Work:**
- `agent.yml` schema struct + loader + validation (Section 4.3).
- Bootstrap credential env var presence check (Section 5.3) — fails loudly and descriptively if `INFISICAL_CLIENT_ID`, `INFISICAL_CLIENT_SECRET`, or `POSTGRES_DSN` are missing, even though nothing consumes them yet.
- Define `ConfigProvider`, `SecretProvider`, `StateStore`, `LogStore` interfaces exactly as specified in Section 5.1, including the `SetSecret` method.
- Provider factory skeleton (Section 5.2) that will register implementations as later milestones add them.
- Baseline systemd unit file: `User=homestead`, `EnvironmentFile=/etc/homestead/secrets.env`, `Restart=on-failure`/`RestartSec=10`, `After=docker.service`/`Requires=docker.service`. Full hardening directives (`NoNewPrivileges`, `ProtectSystem=strict`, `ReadWritePaths`, `CapabilityBoundingSet`) are deferred to Milestone 12, once every path the process touches is known.

**Acceptance criteria:** Installed as a systemd service on the real host with a deliberately broken `agent.yml` (missing required field), the service fails to start and `journalctl -u homestead` shows a specific, actionable error naming the missing field — not a stack trace. With a valid `agent.yml` and valid bootstrap env vars present, the service starts and stays running (even though it does nothing else yet), and `systemctl status homestead` shows it active.

---

## Milestone 2: Git Config Provider and Manifest Parsing

**Goal:** The agent polls a real Git repository on a fixed interval, detects commits, and parses/validates the manifest — this is the first milestone with a visible, continuous production behavior.

**Depends on:** Milestone 1 (config loading, `ConfigProvider` interface), Milestone 0 (a real repo to poll).

**Design doc sections:** 6 (Git config provider — full section), 9.1–9.4 (repo layout, manifest schema including `database_clusters:`, stack compose file expectations, validation rules), 11.1 (polling loop), 11.2 (change detection — manifest-hash portion only; stack/cluster diffing is added in later milestones since nothing deploys yet).

**Primary packages:** `internal/providers/config/git`, `internal/manifest` (schema types + parser + Section 9.4 validator).

**Work:**
- Git implementation of `ConfigProvider.Fetch` (Section 6.1): clone-if-absent, `git fetch`, SHA comparison, checkout, parse `manifest.yml`.
- SSH key auth (Section 6.2) — HTTPS/PAT alternative can wait for a later milestone unless immediately needed.
- Dependency validation on startup (Section 6.3): `git` binary present, SSH key present with correct permissions, remote reachable via `git ls-remote`, local clone path writable.
- Full `Manifest` struct covering both `stacks:` and `database_clusters:` (Section 9.2), including the nested `databases[].access[]` tier/grant structure, even though nothing acts on it yet — the schema needs to be complete and stable now so later milestones aren't retrofitting parser changes. Note there is no database-related field on the service struct at all — access is declared entirely on the cluster side.
- Section 9.4 validation rules, writing `manifest_validation_failed` pipeline events... to logs for now (state store doesn't exist until Milestone 4 — use structured stdout logging as a stand-in, and note in that milestone's TDD plan that this call site gets rewired to `StateStore.RecordEvent` once Milestone 4 lands).
- Wire the polling loop (Section 11.1) to call `Fetch` on `poll_interval`, log "manifest unchanged" or "manifest changed: `<hash>`, N stacks, M clusters" — no deployment action yet.

**Acceptance criteria:** Point the agent at the real Milestone 0 repo. Push a commit changing `manifest.yml`. Within one poll interval, the agent's logs show the new commit SHA detected and the manifest successfully parsed. Push a commit with an intentionally invalid manifest (e.g., a `compose:` path that doesn't exist) and confirm the agent logs a validation failure and continues operating on the last valid manifest rather than crashing.

---

## Milestone 3: Local Health/Status Endpoint

**Goal:** External observability into the agent before any deployment capability exists — small, high-value, low-risk milestone to slot in early.

**Depends on:** Milestone 2 (something for `/status` to report on — config provider reachability/last-poll time).

**Design doc sections:** 4.6 (full section).

**Primary packages:** `internal/agent` (or a new `internal/health` package).

**Work:**
- `GET /health` — `200 OK` liveness only.
- `GET /status` — JSON with `config_provider` reachability/last-poll detail (state store, secret provider, and backup container fields get added incrementally as those milestones land — the JSON shape grows, it doesn't get built all at once).
- Bind to `127.0.0.1:9090` (configurable via `health.bind_address`/`health.port` in `agent.yml`, added in Milestone 1's config schema).

**Acceptance criteria:** `curl http://127.0.0.1:9090/health` returns `200 ok` while the agent is running. `curl http://127.0.0.1:9090/status` returns JSON showing the config provider as reachable and the last successful poll timestamp, and returns `503` with the same shape if the git remote becomes unreachable (test by revoking the deploy key temporarily).

---

## Milestone 4: State Store (PostgreSQL) — Manually Provisioned

**Goal:** Durable state persistence, running against a manually-started PostgreSQL container — not yet the agent-bootstrapped behavior (that's Milestone 11), but real and production-usable now.

**Depends on:** Milestone 1 (`StateStore` interface, bootstrap credential validation for `POSTGRES_DSN`).

**Design doc sections:** 8.2 (schema — implement all four tables now, even though `backup_records`/`service_state` have no writers yet, so later milestones don't need a schema migration to add columns), 8.3 (portal read-only role — create the role and grant now even though nothing consumes it until Phase 2).

**Primary packages:** `internal/providers/state/postgres`.

**Work:**
- Schema migrations via `golang-migrate`, run automatically on startup (Section 8.2).
- `StateStore` implementation using `pgx/v5/pgxpool` (Section 11.5's "state store writes" concurrency note — connection pooling and per-operation transactions apply from the start).
- Connectivity check on startup: agent fails to proceed past startup if PostgreSQL is unreachable (Section 4.4 step 5, manual-provisioning variant — the "deploy the state store stack" branch is Milestone 11).
- Rewire Milestone 2's stand-in logging for `manifest_validation_failed` to `StateStore.RecordEvent`.
- Add `state_store` reachability to `/status` (Milestone 3).

**Acceptance criteria:** Manually run `docker run postgres:16` on the host with the schema's expected role/database, point `POSTGRES_DSN` at it, start the agent, and confirm via `psql` that `pipeline_events` gains rows as the agent polls and (if you push an invalid manifest) records validation failures. Kill the Postgres container and confirm `/status` reports `state_store.reachable: false` with a `503`.

---

## Milestone 5: Secret Provider (Infisical)

**Goal:** The agent can authenticate to Infisical and fetch secrets — the last input the deployment pipeline needs before it can run.

**Depends on:** Milestone 1 (`SecretProvider` interface, bootstrap credential validation for `INFISICAL_CLIENT_ID`/`INFISICAL_CLIENT_SECRET`).

**Design doc sections:** 7.1–7.4 (full section, including `SetSecret` — Section 7.3 — even though nothing calls it until Milestone 9).

**Primary packages:** `internal/providers/secret/infisical`.

**Work:**
- Machine Identity auth (client credentials flow), token caching and refresh (Section 7.1).
- `GetSecrets` — batch fetch per project (Section 7.2).
- `SetSecret` — implemented now even though its only caller (database credential provisioning) doesn't exist until Milestone 9, so Milestone 9 isn't blocked on an Infisical API detail.
- Add `secret_provider` reachability to `/status`.

**Acceptance criteria:** With a real Infisical project and a couple of test secrets, add a temporary debug code path (removable before Milestone 7, or gated behind a flag) that fetches and logs (metadata only — never the value) that N secrets were retrieved successfully for a given project reference. Confirm token refresh works by running the agent past the token's expiry and confirming no auth failure in logs.

---

## Milestone 6: Docker Swarm Foundations

**Goal:** The agent can talk to the Docker daemon and establish the baseline Swarm/network state every later milestone assumes exists.

**Depends on:** Milestone 1 (provider factory pattern extends naturally to a non-provider Docker client wrapper).

**Design doc sections:** 10.1 (Swarm mode), 13.3–13.4 (`homestead_backup` network creation and lifecycle — per-cluster networks come in Milestone 8), 4.4 step 3 (add the `docker` binary presence check alongside the `git` check added in Milestone 2).

**Primary packages:** `internal/docker`, `internal/network`.

**Work:**
- Docker client wrapper (Section 4.5's `internal/docker`) — verifies Swarm mode is active on startup, fails descriptively if not (single-node manager is a manual prerequisite, not something the agent initializes itself, per Section 10.1).
- `docker` binary presence validation added to startup (alongside `git`, established in Milestone 2).
- Create `homestead_backup` network on startup if absent (Section 13.3/13.4); do not delete on shutdown.

**Acceptance criteria:** On a host with Docker installed but Swarm mode not initialized, the agent fails to start with a message telling the operator to run `docker swarm init`. After running `docker swarm init` manually, the agent starts successfully and `docker network ls` shows `homestead_backup` present.

---

## Milestone 7: Application Stack Deployment Pipeline (No Database Dependencies)

**Goal:** The agent deploys a real application stack with no database dependency, end to end — this is the milestone the whole plan has been building toward, and the first one that does something a home-lab operator would actually use day to day.

**Depends on:** Milestones 2 (manifest/change detection), 4 (state recording), 5 (secrets), 6 (Docker/Swarm).

**Design doc sections:** 9.3 (stack compose files — the no-database example), 10.2–10.4 (stack deployment via CLI, rolling updates, health checks), 11.2 (change detection — stack portion: image tag, secret key list; the grant-scanning portion of change detection is added in Milestone 9), 11.3 (deployment sequence — skip steps 2a–2c, which are added in Milestone 9), 11.4 (retry/backoff), 11.5 (concurrency model — polling loop and per-stack deployment lock only; backup/cluster mutex sections come in Milestones 8–10).

**Primary packages:** `internal/deployment`, extends `internal/agent` (polling loop now dispatches real deployments instead of just logging).

**Work:**
- Stack-level change detection (image tag, secret key list, compose file content hash).
- Deployment sequence (Section 11.3, database steps omitted): `RecordDeployment` → `GetSecrets` → `docker stack deploy` (Section 10.2, subprocess-only secret injection, no shell interpolation) → poll for health → `UpdateDeployment`/`UpdateServiceState`.
- Retry with exponential backoff (Section 11.4) on failure.
- Per-stack deployment lock via `sync.Map` (Section 11.5, polling loop + per-stack lock subsections only).

**Acceptance criteria:** Add a real application stack (not named in any `database_clusters[].databases[].access[].grants`) to `stacks/dev/` in the Milestone 0 repo, matching the Section 9.3 example shape. Push it, confirm the agent deploys it within one poll interval and `docker service ls` shows it running and healthy. Push a new image tag and confirm a rolling update happens (`docker service ps` shows `start-first` ordering). Push a manifest change pointing at a nonexistent image tag and confirm the agent retries per the documented backoff schedule, then marks the deployment `failed` in the state store without blocking other stacks.

---

## Milestone 8: Database Cluster, Logical Database, and Access Provisioning

**Goal:** The agent can provision a database cluster container, every logical database declared on it, and every access-tier role and credential those databases grant — entirely from the cluster's own manifest entry. No application stack can consume any of this yet, but everything the cluster owns is fully provisioned, self-contained infrastructure by the end of this milestone.

**Depends on:** Milestone 6 (Docker/Swarm), Milestone 7's deployment-sequence pattern (cluster provisioning structurally mirrors it), Milestone 5's `SetSecret` (credential storage — pulled forward from what was a separate step in the old model, since provisioning is now fully self-contained within cluster deployment).

**Design doc sections:** 12 opening (cluster vs. logical database framing, access declared entirely on the cluster side), 12.1 (provisioning model — Postgres/16 template, and the full 7-step sequence including admin credential generation and per-database/per-grant provisioning), 12.2 (administrative credential; logical database and access tier provisioning — the `owner`/`read_write`/`read_only` → SQL mapping), 12.3 (network creation only — the Compose overlay that *attaches* a consuming stack is Milestone 9), 11.2/11.5 (extend change detection and the concurrency model to cover `database_clusters:` — including its nested `databases[]`/`access[]` content, not just presence/absence — as a diffed, independently-locked entity, per-cluster mutex).

**Primary packages:** `internal/deployment` (extends to cover cluster provisioning), new `internal/database` package for cluster templates, role/permission-tier SQL generation, and credential provisioning.

**Work:**
- `postgres`/`16` provisioning template (image, volume mount, health check).
- Full cluster deployment sequence (Section 12.1, all 7 steps): container deploy, admin credential generation + `SetSecret` write keyed by cluster name, then — reading only this cluster's own `databases[]` list — for each logical database: create it with its one `owner` role, then for every other tier's grantee, create a dedicated role with that tier's grant set (`read_write`/`read_only` SQL per Section 12.2) and `SetSecret`-write its credential, keyed by cluster/database/grantee. All of this is driven solely by the cluster's manifest entry — no scan of `stacks:` at any point in this milestone.
- Per-cluster network creation, named `homestead_cluster_<name>` (Section 12.3, creation only — attachment to consumer stacks is Milestone 9).
- Per-cluster deployment lock, structurally identical to the per-stack lock from Milestone 7 but keyed by cluster name (Section 11.5).
- Extend `database_clusters:` change detection to cover changes to `databases[]` and `access[]` content, not just whole-cluster add/remove (Section 11.2).
- Idempotency: redeploying the same cluster entry does not regenerate credentials or recreate roles/databases that already exist (Section 12.2's "provisioning happens once per triple" rule).

**Acceptance criteria:** Add a `database_clusters:` entry to `manifest.yml` in the Milestone 0 repo with one logical database, an `owner` grant, and a `read_only` grant naming two different `stack/service` pairs (neither of which needs to exist as a real deployed stack yet for this milestone). Confirm the agent provisions a running, healthy Postgres 16 container within one poll interval, `docker network ls` shows `homestead_cluster_<name>` created, and `psql` as the generated admin credential (read from Infisical) shows the logical database exists with one owner role and one additional read-only role, each with a distinct generated password stored in Infisical. No application stack can reach any of this yet — that's expected at this milestone. Redeploy with no manifest change and confirm no roles are recreated and no passwords change.

---

## Milestone 9: Consumer Injection and Network Wiring

**Goal:** An application service named in a database's `access[].grants` actually receives a working, correctly-scoped connection to that database — this is the milestone that makes database clusters useful to a running app, not just provisioned.

**Depends on:** Milestone 8 (clusters, databases, roles, and credentials already fully provisioned — this milestone only *consumes* them), Milestone 7 (deployment sequence to extend with the injection steps).

**Design doc sections:** 12.2's "Injection" subsection (the deploy-time reverse lookup over `database_clusters[].databases[].access[].grants` — an in-memory manifest scan, not a re-provisioning step), 12.3 (Compose overlay generation for network attachment, now implemented), 11.2 (change detection's grant-scanning portion, now implemented), 11.3 steps 2a–2c (now implemented in the deployment sequence — note step 2b is a defensive idempotent check, not primary provisioning, since Milestone 8 already provisions on the cluster's own deploy cycle).

**Primary packages:** `internal/deployment` (extends with the reverse-lookup and overlay-generation steps).

**Work:**
- Deploy-time reverse lookup (Section 12.2): for the stack/service being deployed, scan the parsed manifest's `database_clusters[].databases[].access[].grants` for matches.
- `<CLUSTER_NAME>_<DATABASE_NAME>_DATABASE_URL` injection into the consumer's container, for each match, via the existing secret-injection path from Milestone 7 (`GetSecrets` against the credential Milestone 8 already wrote to Infisical).
- Compose overlay generation for network attachment (Section 12.3) — a second `--compose-file` layered onto the operator's compose file at `docker stack deploy` time, for every cluster the deploying stack has at least one grant against.
- Deployment sequence steps 2a–2c now implemented (Section 11.3): 2a confirms the granting cluster is healthy, 2b is the idempotent existence check (real provisioning already happened in Milestone 8), 2c generates the overlay.
- Grant-scanning change detection (Section 11.2): a stack redeploys if its set of grants, or the tier of any existing grant, changed since the last deploy.

**Acceptance criteria:** Using the cluster provisioned in Milestone 8, deploy the two application stacks its `owner` and `read_only` grants name (matching the Section 9.3 no-`postgres`-service example — neither stack's Compose file or manifest entry has any database-related field). Confirm each container receives `<CLUSTER_NAME>_<DATABASE_NAME>_DATABASE_URL` set to its own role's credential, the owner service can write and the read-only service's writes are rejected by Postgres, and both are on the cluster's network. Redeploy either service and confirm its credential does not change. Remove the read-only grant from the manifest and confirm (Section 12.4) that service's role is revoked without any backup being triggered and without affecting the owner's access.

---

## Milestone 10: Backup Subsystem

**Goal:** Database clusters are actually protected — pre-deploy backups, scheduled backups, and safe destructive removal.

**Depends on:** Milestone 9 (a cluster with real consumer data worth backing up), Milestone 6 (Docker/Swarm foundations the backup container deploys onto).

**Design doc sections:** 12.4 (lifecycle: change detection and removal — the destructive backup-then-teardown sequence), 12.5 (pre-deploy backup), 12.6 (volume validation), 12.7 (backup architecture — dedicated backup container, `pg_dumpall`, credential reuse and subsequent injection into the `docker exec` subprocess only), 12.8 (scheduled backups via `robfig/cron`), 13.2 (per-cluster network — backup container joins each), 15.4's backup-credential extension.

**Primary packages:** new `internal/backup` package.

**Work:**
- Backup container deployment (manually provisioned for now, consistent with Milestone 4's "manual bootstrap first" pattern — Milestone 11 makes this agent-bootstrapped).
- Backup container joins `homestead_backup` plus each per-cluster network as clusters are provisioned (retroactively wire this into Milestone 8's provisioning sequence).
- Pre-deploy backup (`pg_dumpall`, Section 12.7) gating any cluster redeploy or destructive removal, aborting on failure (Section 12.5).
- Volume validation before cluster redeploy (Section 12.6).
- Three-tier removal from Section 12.4: whole-cluster removal (backup → stop → remove volume, deliberately destructive); single logical-database removal (full-cluster backup as safety net, then `DROP DATABASE` for just that entry, cluster and other databases untouched); single grant revocation (no backup — `REVOKE`/`DROP ROLE` only, non-destructive to data, can happen on the same manifest-change cycle as Milestone 9's grant-scanning deploy). Test the destructive paths against disposable data only.
- Scheduled backups via `robfig/cron`, per-cluster mutex coordination with in-progress deployments (Section 12.8, Section 11.5's backup/cluster interaction table), retention enforcement.
- Backup file naming (`<cluster_name>_<timestamp>.sql.gz`) and `backup_records` writes.

**Acceptance criteria:** Trigger a manual redeploy of the Milestone 8 cluster and confirm a pre-deploy backup file appears at the configured destination before the redeploy proceeds. Wait for a scheduled backup to fire per its cron expression and confirm the same. On a disposable test cluster with two logical databases, remove just one `databases[]` entry and confirm: a full-cluster backup is written, only that logical database is dropped, and the other database and the cluster container are untouched. Remove the cluster's entire `database_clusters:` entry on a separate disposable cluster and confirm: a final backup is written, the container stops, and the volume is removed. Fire a scheduled backup while a redeploy is in progress and confirm it's skipped and recorded with reason `deployment_in_progress`.

---

## Milestone 11: Agent-Bootstrapped State Store and Backup Container

**Goal:** Close the loop on Section 8.1's actual decision — replace Milestones 4's and 10's manual provisioning steps with the agent bootstrapping both itself, from nothing but the agent binary and `agent.yml`.

**Depends on:** Milestone 7 (deployment capability, required for the agent to deploy its own state store and backup container as Swarm stacks), Milestone 4 (state store already working manually — this milestone changes *how it gets started*, not its schema or interface), Milestone 10 (backup container already working manually — same change in kind).

**Design doc sections:** 8.1 (full section — this is the milestone that actually implements the decided behavior), 4.4 step 5–6 (startup sequence's bootstrap-if-unreachable branches, now implemented instead of stubbed).

**Primary packages:** `internal/agent` (startup sequence), extends `internal/deployment`.

**Work:**
- On startup, if the state store is unreachable: fetch the manifest, deploy the state store stack (Postgres, per whatever template/manifest entry represents it) before proceeding, initialize schema, then continue normally. Deployment events from this bootstrap deploy are not recorded (Section 8.1's accepted gap).
- On startup, if the backup container is unreachable: deploy it from the manifest before any cluster backups can run (Section 4.4 step 6).

**Acceptance criteria:** On a completely fresh host — no manually-started Postgres, no manually-started backup container — install only the agent binary, `agent.yml`, and bootstrap credentials, then start the service. Confirm the agent deploys its own state store and backup container without operator intervention, and all of Milestones 4–10's acceptance criteria still pass afterward.

---

## Milestone 12: Systemd Hardening and Production Packaging

**Goal:** Lock down the production deployment now that every file path, socket, and directory the agent touches is known.

**Depends on:** All prior milestones (this milestone needs the complete, final runtime footprint to write accurate hardening directives).

**Design doc sections:** 15.2 (systemd hardening — full directive set now, replacing Milestone 1's baseline unit), 15.1/15.3/15.4 (final audit pass — confirm no milestone introduced a violation of these already-stated constraints).

**Work:**
- `NoNewPrivileges=yes`, `ProtectSystem=strict` with `ReadWritePaths` enumerated to exactly the config clone path and backup destination (no broader), `PrivateTmp=yes`, `CapabilityBoundingSet=` scoped to only what Docker socket access requires.
- `homestead` user confirmed in the `docker` group, no broader privileges.
- Security audit pass: grep the codebase for any accidental secret logging, any file write of a secret value, any shell-interpolated subprocess call — confirm zero matches, per the Global Constraints section above.

**Acceptance criteria:** With full hardening enabled, every acceptance criterion from Milestones 1–11 still passes. Attempt to write to a path outside `ReadWritePaths` from within the agent process (e.g., a deliberate test write to `/etc/`) and confirm it's denied by systemd's sandboxing, not just by Unix file permissions.

---

## Notification (Section 14) Coverage Note

Section 14.1 (Phase 1 notification model: write to state store only) is not a separate milestone — it falls out of Milestones 4, 7, and 10 automatically, since every deployment and backup outcome they implement already writes to `deployments`, `pipeline_events`, and `backup_records`. There is no additional Phase 1 notification work beyond what those milestones already do. Section 14.2 (Phase 2 portal read API) and Section 14.3 (future notification provider plugin) are out of scope for this plan.

## Explicitly Out of Scope for This Plan

- **Section 19 open questions** (in-place cluster `engine`/`version` migration; S3-compatible backup destinations) — no milestone above implements these. They remain open design questions, not deferred implementation work; resolve them in `technical-design.md` before scheduling implementation.
- **Phase 2 (frontend portal), Phase 3 (log collection), Phase 4 (metrics), Phase 5 (multi-machine)** — separate roadmaps, written when Phase 1 is complete and in production.
- **HTTPS/PAT Git authentication** (Section 6.2's alternative) — SSH is the Milestone 2 path; add HTTPS support only if an actual need arises.
