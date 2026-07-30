# Home Lab Container Deployment Platform
## Technical Design Document

**Version:** 0.1
**Status:** Draft
**Depends on:** [Product Requirements Document](./product-requirements.md)
**Audience:** Implementer (solo)

---

## 1. Status and Scope

This document records implementation decisions for the Homestead platform and serves as the authoritative reference during development. Sections marked **[OPEN]** require a decision before implementation of that component can begin. All other decisions are settled.

---

## 2. Decisions Summary

| Area | Decision |
|---|---|
| Agent language | Go |
| Agent process model | systemd service; containerized option planned for future |
| Container orchestrator | Docker Swarm |
| Config provider | Git clone/pull |
| Secret provider | Infisical (self-hosted); pluggable via provider interface |
| State store | PostgreSQL |
| Log store | Phase 3; deferred |
| Manifest format | Homestead YAML (two-tier: index + per-stack Docker Compose files) |
| Docker Compose spec | Per-stack compose files conform to the Docker Compose specification |
| Database management | Agent-managed database clusters, decoupled from stacks; top-level `database_clusters:` manifest section; access (tiers + grants) declared entirely on the cluster entry, never on the service; agent owns the cluster container, network, and one credential per grantee |
| Polling strategy | Fixed interval (default 60s, configurable) |
| Deployment failure | Retry with exponential backoff; N attempts (default 3, configurable) |
| Backup storage | Local attached storage |
| Backup execution | Dedicated backup container on the `homestead_backup` network |
| State store hosting | Agent-bootstrapped PostgreSQL, deployed via the manifest |
| Notification (Phase 1) | Write to state store only |
| Notification (Phase 2) | Portal exposes a read API for CI to query deployment status |
| Notification (future) | Modular notification provider plugin |
| Frontend framework | Next.js (React) — Phase 2 |
| Git authentication | SSH key (recommended); HTTPS token supported |
| Stack deploy method | `docker stack deploy` CLI for Phase 1; SDK Services API migration planned |
| Health/status endpoint | Local HTTP server on `127.0.0.1:9090` (configurable); `/health` liveness, `/status` readiness detail |
| Prod vs. dev review policy | Stack compose files split into `stacks/prod/` and `stacks/dev/`; CODEOWNERS gates `manifest.yml` and `stacks/prod/`, `stacks/dev/` is ungated. Agent has no concept of environment. |

---

## 3. System Architecture

### 3.1 Component Overview

```
┌─────────────────────────────────────────────────────────────┐
│  Host Machine                                               │
│                                                             │
│  ┌──────────────────────┐     ┌────────────────────────┐   │
│  │  Homestead Agent     │     │  Docker Swarm          │   │
│  │  (systemd service)   │────▶│  - application stacks  │   │
│  │                      │     │  - backup container    │   │
│  │  - config provider   │     └────────────────────────┘   │
│  │  - secret provider   │                │                  │
│  │  - state store       │                │                  │
│  │  - deploy loop       │     ┌──────────▼─────────────┐   │
│  └──────────────────────┘     │  PostgreSQL             │   │
│           │                   │  (state store)          │   │
│           └──────────────────▶│                         │   │
│                               └─────────────────────────┘   │
└─────────────────────────────────────────────────────────────┘
         │ polls                       │ read-only
         ▼                             ▼
┌─────────────────────┐     ┌─────────────────────────────────┐
│  Config Repo        │     │  Frontend Portal (Phase 2)      │
│  (GitHub)           │     │  (Next.js, Cloudflare tunnel)   │
└─────────────────────┘     └─────────────────────────────────┘
         │ references
         ▼
┌─────────────────────┐
│  Secret Store       │
│  (Infisical)        │
└─────────────────────┘
```

### 3.2 Trust Boundaries

- The agent is the only component with write access to the state store and with Docker socket access.
- The frontend portal has read-only access to the state store, enforced at the PostgreSQL role level.
- The agent has no inbound network interface. All outbound communication is initiated by the agent (git fetch, Infisical API, Docker socket).
- The frontend portal cannot influence agent behavior. It has no path to Docker, the config repo, or the agent process.

### 3.3 Data Flow — Deployment

```
Config Repo ──git fetch──▶ Agent ──docker stack deploy──▶ Docker Swarm
                              │                                  │
              Infisical ◀─────┤ (fetch secrets)                  │
                              │                                  │
                              └──write event──▶ PostgreSQL ◀── Portal (read)
```

---

## 4. Backend Agent

### 4.1 Language and Runtime

The agent is written in **Go**. Rationale:

- Produces a single static binary with no runtime dependency on the host.
- Strong typing and explicit error handling are well-suited to an orchestration process where silent failures are dangerous.
- The official Docker SDK for Go (`github.com/docker/docker/client`) provides full access to the Docker API.
- Native concurrency primitives handle the polling loop, scheduled backup jobs, and deployment goroutines cleanly.

### 4.2 Process Model

The agent runs as a **systemd service** under a dedicated, unprivileged user (`homestead`). A containerized deployment mode is deferred to a future phase.

Relevant systemd unit properties:

- `User=homestead` — unprivileged service account.
- `EnvironmentFile=/etc/homestead/secrets.env` — loads bootstrap credentials into the process environment at startup (see Section 15.1).
- `Restart=on-failure` / `RestartSec=10` — automatic restart on crash.
- `After=docker.service` / `Requires=docker.service` — ensures Docker is available before the agent starts. No separate systemd dependency on PostgreSQL is needed — the agent bootstraps the state store itself as part of its own startup sequence (see Section 8.1).

### 4.3 Agent Configuration

The agent reads its own configuration from `/etc/homestead/agent.yml` on startup. This file is not managed by the agent — it is set by the operator during initial setup.

```yaml
config_provider:
  type: git
  git:
    repo_url: git@github.com:myorg/homestead-config.git
    branch: main
    local_path: /var/lib/homestead/config
    ssh_key_path: /etc/homestead/ssh/id_ed25519
    poll_interval: 60s

secret_provider:
  type: infisical
  infisical:
    url: https://infisical.mylab.com
    # INFISICAL_CLIENT_ID and INFISICAL_CLIENT_SECRET loaded from environment

state_store:
  type: postgres
  postgres:
    # POSTGRES_DSN loaded from environment

log_level: info

deployment:
  max_retries: 3
  retry_base_interval: 30s

health:
  bind_address: 127.0.0.1
  port: 9090
```

### 4.4 Startup Sequence

1. Load and validate agent configuration from `/etc/homestead/agent.yml`.
2. Validate that all required environment variables (bootstrap credentials) are present.
3. Validate that required external tools are installed (`git`, `docker`).
4. Initialise the configured providers (config, secret, state store).
5. Verify state store connectivity. If unreachable, fetch the manifest and deploy the state store stack before proceeding (see Section 8.1). Once reachable, apply any pending schema migrations.
6. Ensure the `homestead_backup` Docker network exists; create it if not. Verify the backup container is deployed and healthy; if unreachable, deploy it (see Section 12.7).
7. Start the local health/status HTTP server (see Section 4.6).
8. Enter the main polling loop.

### 4.5 Package Structure

```
homestead-agent/
├── cmd/
│   └── agent/
│       └── main.go              # entry point; wires providers and starts agent
├── internal/
│   ├── agent/                   # core polling loop and deployment orchestration
│   ├── config/                  # agent config file loading and validation
│   ├── manifest/                # manifest schema types and parser
│   ├── deployment/              # per-service deployment logic and retry
│   ├── backup/                  # backup scheduling and execution
│   ├── docker/                  # Docker client wrapper and Swarm operations
│   ├── network/                 # Docker network lifecycle management
│   └── providers/
│       ├── config/
│       │   ├── provider.go      # ConfigProvider interface
│       │   └── git/             # Git implementation
│       ├── secret/
│       │   ├── provider.go      # SecretProvider interface
│       │   └── infisical/       # Infisical implementation
│       └── state/
│           ├── store.go         # StateStore interface
│           └── postgres/        # PostgreSQL implementation
└── go.mod
```

### 4.6 Health and Status Endpoint

The agent exposes a local-only HTTP server for liveness and readiness checks, bound to `health.bind_address:health.port` in `agent.yml` (default `127.0.0.1:9090`). Binding to `127.0.0.1` keeps the endpoint unreachable off-host, consistent with the PRD requirement that the agent have no inbound network interface reachable from outside the host (PRD BA-01) — this is a local diagnostic surface for systemd and host-local monitoring tools, not a network API.

Two endpoints are exposed:

- **`GET /health`** — simple liveness check. Returns `200 OK` if the agent process is running and the main polling loop is alive (not deadlocked or panicked). Returns no body detail beyond a plain `ok`. This is what `systemd`'s `ExecStartPost`/watchdog or an external process supervisor should poll.
- **`GET /status`** — readiness and dependency detail. Returns `200 OK` with a JSON body describing the state of each dependency:

```json
{
  "status": "ok",
  "state_store": { "reachable": true },
  "config_provider": { "reachable": true, "last_poll_at": "2026-07-30T14:32:00Z", "last_manifest_hash": "a1b2c3d" },
  "secret_provider": { "reachable": true },
  "backup_container": { "reachable": true }
}
```

`/status` returns `503 Service Unavailable` (with the same JSON body) if any dependency is unreachable, so it can also be used as a stricter readiness probe where a degraded dependency should be treated as unhealthy. `/health` never reflects dependency state — it only reflects process liveness, so a database outage does not cause systemd to restart an otherwise-healthy agent process.

Both endpoints are read-only and unauthenticated, consistent with binding to loopback only. Neither endpoint accepts any input beyond the HTTP method and path.

---

## 5. Plugin Architecture

### 5.1 Provider Interfaces

All provider interfaces are defined in Go. The agent core depends only on these interfaces — never on a concrete implementation. Implementations are selected and constructed at startup based on `agent.yml`.

```go
// ConfigProvider reads the deployment manifest from the configured source.
type ConfigProvider interface {
    // Fetch returns the current manifest and its content hash.
    // If hash equals lastHash, the manifest is unchanged: returns (nil, lastHash, nil).
    // Implementations must validate git and any other required dependencies on first call.
    Fetch(ctx context.Context, lastHash string) (manifest *Manifest, hash string, err error)
}

// SecretProvider retrieves secret values by key at deploy time.
type SecretProvider interface {
    // GetSecrets retrieves all requested keys from the given project in a single call.
    // Returns a map of env var name → secret value.
    GetSecrets(ctx context.Context, projectRef string, keys []string) (map[string]string, error)

    // SetSecret writes a single key/value pair to the given project, creating or
    // overwriting it. Used by the database cluster provisioning pipeline (Section 12) to
    // store generated per-consumer database credentials. Not used for any other purpose —
    // the agent does not otherwise write to the secret store.
    SetSecret(ctx context.Context, projectRef string, key string, value string) error
}

// StateStore persists deployment events and pipeline state.
type StateStore interface {
    RecordDeployment(ctx context.Context, d Deployment) (id string, err error)
    UpdateDeployment(ctx context.Context, id string, status DeploymentStatus, outcome *DeploymentOutcome) error
    RecordEvent(ctx context.Context, deploymentID string, event PipelineEvent) error
    RecordBackup(ctx context.Context, b BackupRecord) error
    UpdateServiceState(ctx context.Context, s ServiceState) error
}

// LogStore collects and stores container log output. Phase 3 — not implemented in Phase 1.
type LogStore interface {
    Write(ctx context.Context, serviceID string, entries []LogEntry) error
}
```

### 5.2 Provider Selection

Provider implementations are registered in a factory function keyed by the `type` field in `agent.yml`. Adding a new implementation requires only:

1. Implementing the relevant interface.
2. Registering the implementation in the factory.
3. Adding any new configuration fields to the agent config schema.

No changes to agent core logic are required.

### 5.3 Bootstrap Credentials

Bootstrap credentials are the credentials the agent uses to authenticate to external services (Infisical, PostgreSQL) before it can retrieve any other secrets. They cannot be stored in the secret store.

Bootstrap credentials are loaded from environment variables set via the systemd `EnvironmentFile` directive, pointing to `/etc/homestead/secrets.env`:

```
INFISICAL_CLIENT_ID=<machine-identity-client-id>
INFISICAL_CLIENT_SECRET=<machine-identity-client-secret>
POSTGRES_DSN=postgres://homestead:<password>@localhost:5432/homestead?sslmode=disable
```

This file must be:
- Owned by `root:homestead`.
- Mode `0640` (readable by the homestead service user, not world-readable).

The agent validates that all required environment variables are present at startup and exits with a descriptive error if any are missing.

---

## 6. Config Provider — Git Implementation

### 6.1 Mechanism

The Git config provider maintains a local clone of the config repository at the path specified in `agent.yml` (`local_path`). On each poll:

1. Run `git fetch origin`.
2. Compare `origin/<branch>` commit SHA to the last-seen SHA.
3. If unchanged, return `(nil, lastHash, nil)`.
4. If changed, run `git checkout origin/<branch>` to update the working tree.
5. Parse and return the manifest from `manifest.yml` at the repo root.

The commit SHA is used as the content hash, making change detection cheap and unambiguous.

### 6.2 Authentication

SSH key authentication is the recommended approach:

- An Ed25519 key pair is generated during initial setup.
- The private key is stored at `/etc/homestead/ssh/id_ed25519` with mode `0600`, owned by `homestead`.
- The public key is added as a deploy key on the config repository (read-only access).
- The Git provider configures the SSH command via `GIT_SSH_COMMAND` when invoking git operations.

HTTPS with a personal access token (PAT) is also supported as an alternative. The token is stored as `GIT_TOKEN` in `secrets.env` and passed via the credential helper. SSH is preferred as SSH keys do not expire.

### 6.3 Dependency Validation

On startup, the Git provider validates:

- `git` binary is present and executable.
- The configured SSH key file exists and has correct permissions.
- The remote repository is reachable (performs an initial `git ls-remote`).
- The local clone path is writable. If the local clone does not exist, performs an initial `git clone`.

Validation failures produce descriptive errors and prevent the agent from starting.

### 6.4 Change Detection

The provider stores the last-seen commit SHA in memory. On restart, the agent re-reads the current manifest regardless of SHA — this ensures any changes made while the agent was offline are applied on next startup.

---

## 7. Secret Provider — Infisical Implementation

### 7.1 Authentication

The agent authenticates to Infisical using **Machine Identity** (client credentials flow). The client ID and client secret are loaded from environment variables at startup (see Section 5.3). The implementation fetches and caches an access token, refreshing it before expiry.

### 7.2 Secret Fetching

For each service deployment, the agent calls `SecretProvider.GetSecrets()` with the service's `secret_project` reference and the list of secret keys declared in the manifest. The Infisical implementation calls the Infisical REST API to retrieve all requested keys in a single request per project.

Secrets are held in memory only for the duration of the deployment operation and are not written to disk or logged.

### 7.3 Secret Writing

The Infisical implementation also satisfies `SecretProvider.SetSecret()` (Section 5.1), used exclusively by database cluster credential provisioning (Section 12.2). Two kinds of generated credential are written to a dedicated Infisical project (e.g. `homestead-databases`): each cluster's own administrative credential, keyed by cluster name (e.g. `MYAPP_POSTGRES_ADMIN_URL`), and one credential per `(cluster, database, grantee)` triple, keyed by cluster, database, and grantee service name (e.g. `MYAPP_POSTGRES_MYAPP_API_DATABASE_URL`). Grantee credentials are read back through the normal `GetSecrets()` path at deploy time like any other declared secret; the administrative credential is read back only by the agent's own cluster-provisioning and backup code paths (Section 12.2, Section 12.7) and is never returned to a consumer's `GetSecrets()` call. The agent never writes to the `secret_project` a service declares for its own manifest-authored secrets — only to the dedicated database-credentials project it manages itself.

### 7.4 Secret Injection Model

Secrets are injected into containers as environment variables at deploy time. The agent constructs a `map[string]string` of `ENV_VAR_NAME → value` and passes this to the Docker stack deployment (see Section 10.2). Application containers declare which env vars they expect; they have no knowledge of or dependency on Infisical.

---

## 8. State Store — PostgreSQL Implementation

### 8.1 Hosting

**Decision: Agent-bootstrapped.** PostgreSQL is defined in the manifest like any other stack. On startup, if the state store is unreachable, the agent deploys the state store stack first (before reading any other state), initialises the schema, and then proceeds normally. Deployment events from the state store's own initial deploy are not recorded (accepted as a known gap).

This is the consistent pairing with the backup execution model (Section 12.7): the agent already owns bootstrapping the dedicated backup container as Swarm infrastructure, so having it also bootstrap the state store keeps the agent responsible for its full runtime infrastructure rather than splitting responsibility between the agent and a separate systemd-managed component. It also means a single machine can be brought up from nothing but the agent binary and `agent.yml` — no separate database provisioning step is required before the agent can run.

The agent requires a running PostgreSQL instance to record deployment state. Because PostgreSQL is itself managed by the agent as a Swarm stack, the startup sequence (Section 4.4) must account for the ordering problem: the agent cannot record state until PostgreSQL is running, but PostgreSQL isn't running until the agent deploys it. This is handled by treating the state store stack as a special case deployed before the polling loop starts, using the manifest's committed state (or a minimal bootstrap manifest, if the state store definition is not yet present in the config repo) rather than waiting on a state-store write to succeed first.

Rejected alternatives are recorded in Section 18.15.

### 8.2 Schema

```sql
-- Tracks each deployment attempt for a service.
CREATE TABLE deployments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
    manifest_hash   TEXT NOT NULL,
    image           TEXT NOT NULL,
    status          TEXT NOT NULL,  -- pending | running | succeeded | failed
    retry_count     INT NOT NULL DEFAULT 0,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

-- Individual events within a deployment (e.g., "fetching secrets", "rolling update started").
CREATE TABLE pipeline_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id   UUID NOT NULL REFERENCES deployments(id),
    event_type      TEXT NOT NULL,
    message         TEXT NOT NULL,
    metadata        JSONB,
    occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Records the current live state of each deployed service.
CREATE TABLE service_state (
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
    current_image   TEXT NOT NULL,
    status          TEXT NOT NULL,  -- running | degraded | stopped
    last_deployed_at TIMESTAMPTZ,
    PRIMARY KEY (stack_name, service_name)
);

-- Records backup job outcomes. Always keyed by cluster name — backups operate
-- at cluster granularity (Section 12.5), never per logical database or app-stack.
CREATE TABLE backup_records (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster_name    TEXT NOT NULL,
    backup_type     TEXT NOT NULL,  -- scheduled | pre-deploy
    status          TEXT NOT NULL,  -- succeeded | failed
    destination     TEXT NOT NULL,
    size_bytes      BIGINT,
    error_message   TEXT,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);
```

Schema migrations are managed by the agent using an embedded migration library (e.g., `golang-migrate`). Migrations run automatically on startup before the polling loop begins.

### 8.3 Portal Access

A dedicated PostgreSQL role `homestead_portal` is created with `SELECT`-only privileges on all tables. The frontend portal connects using this role. Read-only access is enforced at the database credential level, not at the application level.

```sql
CREATE ROLE homestead_portal LOGIN PASSWORD '<password>';
GRANT SELECT ON ALL TABLES IN SCHEMA public TO homestead_portal;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO homestead_portal;
```

---

## 9. Configuration Repository Structure

### 9.1 Repository Layout

Stack compose files live under `stacks/`, split into two subdirectories by review tier — `stacks/prod/` and `stacks/dev/` — so that GitHub CODEOWNERS and branch protection can require review for one and not the other (Section 9.5). This split is a repository/CI concern only; the agent has no concept of "environment" and treats every stack identically regardless of which subdirectory its compose file lives in (Section 9.5).

```
config-repo/
├── manifest.yml          # homestead manifest index — polled by the agent; always requires review
└── stacks/
    ├── prod/
    │   ├── api.yml       # Docker Compose spec for the prod api stack; requires review
    │   └── dashboard.yml
    └── dev/
        ├── api.yml       # Docker Compose spec for the dev api stack; no review required, updated by CI
        └── dashboard.yml
```

`manifest.yml` is the only file the agent is required to parse, and it must be at the repo root (Section 6.1). It references compose files by relative path, so a stack's `compose:` field simply points at `stacks/prod/api.yml` or `stacks/dev/api.yml` — the agent resolves and reads whichever path is given, with no special handling for either. All compose files must be in the same repository.

`stacks/` itself is a naming convention adopted by this document, not a constraint the agent or `ConfigProvider` enforces. The agent has no hardcoded expectation of a `stacks/` directory, or of any particular directory name or depth — it validates only that a `compose:` path exists in the repo (Section 9.4). An operator is free to use a different layout (e.g. `apps/prod/team_one/api.yml`) as long as `manifest.yml` stays at the repo root and every `compose:` path is correct relative to it.

### 9.2 Manifest Schema

Database **clusters** are declared in a top-level `database_clusters:` section, independent of any stack. A cluster is a single running database engine instance (one container, one running `postgres` process) that may hold **more than one** logical database inside it. Each logical database explicitly lists the `stack/service` consumers granted access to it and what permission tier each gets — access is declared entirely on the cluster side; **app services never declare a database dependency on their own manifest entry**. A cluster is a fully agent-managed resource — there is no corresponding entry in any Compose file. See Section 12 for the full database cluster management model.

```yaml
version: "1"

database_clusters:
  - name: myapp-postgres                # unique cluster identifier
    engine: postgres
    version: "16"
    databases:
      - name: myapp                     # logical database name, unique within the cluster
        access:
          - tier: owner                 # exactly one owner grant per database
            grants:
              - myapp/api                # <stack>/<service>
          - tier: read_only
            grants:
              - analytics/reporting
              - monitoring/grafana
    backup:
      schedule: "0 2 * * *"             # cron expression (UTC)
      destination: /mnt/backup/myapp-postgres
      retention_days: 7

stacks:
  - name: myapp                        # Swarm stack name; must be unique
    compose: stacks/myapp.yml          # path relative to repo root
    services:
      api:
        type: application
        secret_project: myapp-prod     # Infisical project reference
        secrets:
          - API_KEY                    # env var names to fetch from secret provider

  - name: analytics
    compose: stacks/analytics.yml
    services:
      reporting:
        type: application
        secret_project: analytics-prod
        secrets: []

  - name: monitoring
    compose: stacks/monitoring.yml
    services:
      grafana:
        type: application
        secret_project: monitoring
        secrets:
          - GF_SECURITY_ADMIN_PASSWORD
```

**Field notes:**

- `database_clusters[].name` is the unique cluster identifier. Must be unique across the whole manifest (not just within a stack).
- `database_clusters[].engine` / `version` select the agent's built-in provisioning template (Section 12.1). `postgres` / `16` is the only supported combination in Phase 1.
- `database_clusters[].databases[].name` is a logical database within the cluster, unique within that cluster (not across the whole manifest — `myapp-postgres/myapp` and `other-cluster/myapp` are both valid and distinct).
- `database_clusters[].databases[].access` is a list of permission tiers, each with a `tier` (`owner | read_write | read_only`) and a `grants` list of `<stack>/<service>` references. See Section 12.2 for what each tier grants and why access lives here instead of on the service.
- `database_clusters[].backup` follows the same shape as before, attached to the cluster entry. Backups operate at cluster granularity (Section 12.5) — one backup captures every logical database in the cluster, not just one consumer's.
- `name` (stack) becomes the Docker Swarm stack name. Must be a valid Swarm stack name (alphanumeric, hyphens, underscores).
- `service` keys must exactly match service names in the referenced compose file.
- `type: application` is now the only service type — `type: database` no longer exists (see Section 12).
- A service's Compose file declares the env var it expects (Section 9.3) but the manifest's service entry itself has no database-related field at all — the agent determines what to inject by scanning `database_clusters[].databases[].access[].grants` for that `stack/service` at deploy time (Section 12.2), not by anything declared on the service.
- `secret_project` can be set at the service level. A stack-level default may be added in a future schema version.
- `backup.destination` is a path on the host, expected to be a mounted external storage volume.
- `backup.schedule` follows standard cron syntax. The agent validates the expression on startup.

### 9.3 Stack Compose Files

Stack compose files conform to the **Docker Compose specification**. The agent does not modify or extend the compose spec, and never asks the operator to reference agent-managed resources (networks, database cluster containers) by name. All homestead-specific metadata lives in `manifest.yml`; all cluster network wiring is generated by the agent at deploy time (Section 12.3).

Example stack with an application service that depends on a database cluster:

```yaml
# stacks/myapp.yml
services:
  api:
    image: myrepo/api:1.2.3
    environment:
      - MYAPP_POSTGRES_MYAPP_DATABASE_URL   # injected by the agent; not declared elsewhere in this file
      - API_KEY
    ports:
      - "8080:8080"
    deploy:
      replicas: 1
      update_config:
        order: start-first       # new container starts before old is stopped
        failure_action: rollback
      restart_policy:
        condition: on-failure
    healthcheck:
      test: ["CMD", "curl", "-f", "http://localhost:8080/health"]
      interval: 10s
      timeout: 5s
      retries: 3
```

Note there is no `postgres` service, no `volumes:` block, and no `networks:` block in this file at all — the cluster and its network attachment are entirely agent-managed and never appear in operator-authored Compose. See Section 12.3 for how the agent attaches `api` to `myapp-postgres`'s network without the operator declaring it.

The `deploy.update_config.order: start-first` directive instructs Swarm to start the new container and wait for its health check to pass before stopping the old container. This is the rolling update strategy for all application services.

### 9.4 Validation

On each manifest fetch, the agent validates:

- All referenced compose file paths exist in the config repo.
- Every service key in the manifest matches a service name in the corresponding compose file.
- Every `<stack>/<service>` reference in a `database_clusters[].databases[].access[].grants` list refers to a service that actually exists in `stacks:`.
- Every `database_clusters[].databases[]` entry has exactly one `access` entry with `tier: owner`, and that entry's `grants` list has exactly one member (Postgres requires exactly one owning role per database).
- No `<stack>/<service>` reference appears more than once across all `access` entries for the same database (a service can only hold one permission tier on a given database — ambiguous otherwise, since injection produces one env var per database, not one per tier).
- No two clusters share the same `name`; no two databases within the same cluster share the same `name`; no two stacks share the same `name`.
- All `backup.schedule` values are valid cron expressions.

Validation failures are written as a `pipeline_event` with `event_type: manifest_validation_failed` and the polling loop continues on the last valid manifest.

### 9.5 Review Policy and CODEOWNERS

The config repo needs two different change-review policies operating side by side: routine image-tag bumps to a dev stack should merge with no human review (so an app's own CI can push a new tag on every commit to `main` and have it live within one poll interval), while any change to `manifest.yml` or a prod stack's compose file should require review before merging. GitHub's `CODEOWNERS` file plus the "Require review from Code Owners" branch protection setting is the only native mechanism for a path-scoped review requirement — a review requirement that isn't backed by CODEOWNERS applies uniformly to every PR regardless of which files it touches, so this only works if the repo layout keeps prod- and dev-reviewed paths separable by pattern (Section 9.1).

Given the layout in Section 9.1, `CODEOWNERS` is a small, unambiguous list — no reliance on glob ordering or last-match-wins exceptions:

```
# config-repo/.github/CODEOWNERS
/manifest.yml       @homeowner
/stacks/prod/        @homeowner
```

`stacks/dev/` has no entry and is therefore excluded from the Code Owners review requirement entirely. Whether branch protection additionally requires *some* human-approved PR for every change (even to unowned paths), or allows direct pushes/auto-merge to `main` for dev-tier files, is a choice made in the repository's branch protection settings, not in this document — this document's scope is the file layout that makes either choice expressible.

CODEOWNERS review alone does not enforce anything by itself — a "Require review from Code Owners" rule only takes effect on changes that go through a pull request. For this scheme to actually be enforced rather than merely advisory, the branch protection rule for `main` must also have "Require a pull request before merging" enabled, with direct pushes to `main` disallowed (including for administrators, unless an explicit exception is intended). Without that, `manifest.yml` or a prod stack's compose file could still be pushed straight to `main`, bypassing review entirely.

The same directory-per-owner pattern extends to per-team or per-service review, if different prod apps need different reviewers — e.g. `stacks/prod/team_one/` and `stacks/prod/team_two/`, each with its own `CODEOWNERS` entry (`/stacks/prod/team_one/ @team-one`, `/stacks/prod/team_two/ @team-two`). Because each subdirectory's path is disjoint from the others, this scales to arbitrary depth (down to per-service, if ever needed) without introducing any pattern overlap or last-match-wins ambiguity — the same property that makes the base prod/dev split robust holds at any level of subdivision.

This is a repository configuration concern, not an agent concern: the agent has no visibility into GitHub review state and would deploy a change the moment it lands on the tracked branch (Section 6.1) regardless of how it got there. The mechanism by which a dev stack's compose file gets its image tag bumped on every app-repo commit (e.g. a GitHub Actions workflow in the app's own repo pushing to this repo) is outside Homestead's scope — Homestead only requires that whatever lands on the tracked branch is a valid manifest and set of compose files.

---

## 10. Container Orchestration — Docker Swarm

### 10.1 Swarm Mode

The host machine runs as a single-node Docker Swarm manager. Swarm mode is required even for a single machine because it provides:

- Native rolling update support with configurable ordering.
- Stack-based deployment (multiple services deployed and managed as a unit).
- Placement constraint support for the planned multi-machine expansion.

### 10.2 Stack Deployment

The agent deploys stacks by shelling out to `docker stack deploy`. The agent resolves all secrets before invocation and passes them in the subprocess's environment. The compose file references env vars by name; Docker Compose interpolates them from the subprocess environment.

```go
cmd := exec.CommandContext(ctx, "docker", "stack", "deploy",
    "--compose-file", composePath,
    "--with-registry-auth",
    stackName,
)
cmd.Env = buildEnv(resolvedSecrets) // constructs os.Environ() + resolved secrets
```

Secrets exist only in the subprocess environment and are not written to disk or retained in the agent's own process environment.

**Alternative considered:** Using the Docker SDK Services API directly to create and update individual services, which would avoid shelling out. This provides more programmatic control and is more idiomatic Go, but requires implementing the full stack reconciliation logic that `docker stack deploy` already provides. This is a worthwhile future migration once the agent's deployment behaviour is well-established.

### 10.3 Rolling Updates

Rolling update behaviour is configured in the compose file via the `deploy.update_config` block (see Section 9.3). The agent does not implement rolling update logic itself — it delegates entirely to Docker Swarm. The key settings are:

- `order: start-first` — new container must be healthy before old is terminated.
- `failure_action: rollback` — Swarm automatically rolls back if the new container fails its health check.

This approach is only applied to `type: application` services. Database services receive a different deployment strategy (see Section 12).

### 10.4 Health Checks

Health checks are defined in the compose file per the Docker Compose spec (`healthcheck` block). Swarm uses these to gate rolling updates. The agent does not implement an independent health check layer for application services — Swarm's built-in health check gate is sufficient.

For database services, the agent waits for the container's health check to report healthy before recording a successful deployment.

---

## 11. Deployment Pipeline

### 11.1 Polling Loop

The agent runs a polling loop on the interval configured in `agent.yml` (`config_provider.git.poll_interval`, default 60s). The loop:

1. Calls `ConfigProvider.Fetch()` with the last-seen manifest hash.
2. If no change (`nil` manifest returned), the loop sleeps until the next interval.
3. If a change is detected, the agent computes which stacks and which database clusters have changed by diffing the new manifest against the last-deployed manifest.
4. For each changed cluster, initiates a cluster deployment (see Section 12.1). For each changed stack, initiates a stack deployment (see Section 11.3).

Each changed stack or cluster is dispatched as an independent goroutine. See Section 11.5 for the full concurrency model, including how simultaneous deployments and backup jobs are coordinated.

### 11.2 Change Detection

A stack is considered changed if any of the following differ from the last deployed state:

- Any service's image tag.
- Any service's secret key list.
- Whether this `stack/service` appears in any `database_clusters[].databases[].access[].grants` list, or in a different access tier than before — computed by scanning the cluster definitions for this stack/service, not from anything on the service's own manifest entry (Section 9.2).
- The compose file content hash (computed independently from the manifest hash).

A cluster is considered changed if it is newly added or removed from `database_clusters:`, or if its `databases[]` or `access[]` content differs from the last deployed state (Section 12.4); an in-place change to an existing cluster's `engine` or `version` is not yet handled (Section 19, Open Question 2).

The manifest hash (git commit SHA) is stored in the state store after a successful deployment. On agent restart, the last-deployed hash is read from the state store, not from in-memory state.

### 11.3 Deployment Sequence

For each changed stack, the agent executes the following sequence, recording a `pipeline_event` at each step:

```
1.  RecordDeployment(status=pending)
2.  For each service in the stack granted access to at least one database (found by scanning database_clusters[].databases[].access[].grants for this stack/service, Section 12.2):
    a. Ensure each granting cluster exists and is healthy (see Section 12.1) — abort if not
    b. Ensure a dedicated role and credential exist for each (cluster, database, service) grant, provisioning if needed (see Section 12.2)
    c. Generate the network-attachment Compose overlay for this stack (see Section 12.3)
3.  GetSecrets for all services in the stack (includes injected database credentials, Section 12.2)
4.  Execute `docker stack deploy` with the operator's compose file plus any generated overlay
5.  Poll Swarm until all services reach desired replica count and health
6.  UpdateDeployment(status=succeeded) + UpdateServiceState
```

If any step fails, the deployment moves to the retry logic (Section 11.4). Steps 2a–2c are run in order and must all succeed before any Docker operation is attempted on the stack itself. Cluster and logical-database *provisioning* (creating a new cluster container, a new logical database, or a new grant) and *pre-deploy backup* happen as part of the cluster's own deployment sequence (Section 12.1, Section 12.5), triggered independently when `database_clusters:` changes — not as part of every app stack deploy. Step 2 above only ever *reads* already-provisioned credentials; it never provisions on the app-stack deploy path.

### 11.4 Failure Handling and Retry

On deployment failure, the agent applies exponential backoff retry:

| Attempt | Wait before retry |
|---|---|
| 1 (initial) | — |
| 2 | 30s |
| 3 | 60s |
| 4 | 120s |

After `max_retries` exhausted attempts (default 3, giving 4 total attempts), the deployment is marked `failed` in the state store and the agent waits for the next manifest change before retrying. The failing stack does not block deployment of other stacks.

On each retry, the full deployment sequence (including pre-deploy backup) is re-executed. The `retry_count` field on the deployment record is incremented on each attempt.

Transient failures (network timeouts, brief Swarm unavailability) are the primary target for retry. A fundamentally broken image (bad health check, crash loop) will exhaust retries and halt — the operator must push a corrected image tag or revert the manifest.

### 11.5 Concurrency Model

The agent is single-threaded with respect to manifest polling, but uses goroutines for deployment and backup execution. This section defines the full concurrency model so that the rules are explicit rather than assumed.

#### Polling loop

The polling loop runs on a single goroutine. It is strictly sequential: one `ConfigProvider.Fetch()` call completes before the next begins. The loop does not re-enter while a poll is in progress. If the poll interval elapses while deployments are still running, the next poll fires as scheduled regardless — deployments run independently of the polling loop.

```
polling goroutine:
  while true:
    sleep(poll_interval)
    manifest, hash = ConfigProvider.Fetch(lastHash)
    if manifest changed:
      for each changed stack:
        go deploy(stack)   ← fire-and-forget; does not block the polling loop
    lastHash = hash
```

#### Per-stack deployment lock

Each stack has an associated mutex (held in a `sync.Map` keyed by stack name). A deployment goroutine acquires the lock for its stack before beginning the deployment sequence and releases it on completion or final failure.

If the polling loop detects a change to a stack that is currently deploying (i.e., the lock is held), it does not start a second deployment. Instead, it records the new manifest hash as a pending change for that stack. When the in-progress deployment finishes, the polling loop picks up the pending change on the next poll cycle — it does not need to do anything special, because the next `ConfigProvider.Fetch()` will return the current manifest and the diff will detect the still-outstanding change.

This means:
- Two deployments for the same stack never run concurrently.
- A slow deployment cannot cause a queue of overlapping deployments to pile up.
- Different stacks always deploy concurrently (no cross-stack locking).

#### Backup and cluster deployment interaction

Each cluster name has an associated `sync.Mutex` (held in a `sync.Map` keyed by cluster name) shared by the cluster's own deployment sequence (Section 12.1) and the backup scheduler (Section 12.8). This is separate from the per-stack deployment lock above — an app stack deploy that merely *consumes* a cluster (Section 11.3 step 2) does not acquire the cluster's own mutex; it only reads the cluster's current state and its existing credential.

| Situation | Behaviour |
|---|---|
| A cluster is being (re)provisioned or removed | Acquires the cluster's mutex before running the pre-deploy backup (Section 12.5). Holds the mutex for the duration of the full sequence (backup → docker deploy or removal → health check). |
| Scheduled backup fires for a cluster that is currently being (re)deployed | Attempts to acquire the mutex. Fails immediately (non-blocking `TryLock`). Records a `skipped` entry in `backup_records` with reason `deployment_in_progress`. |
| Scheduled backup fires for a cluster with no deployment in progress | Acquires the mutex, runs the backup, releases the mutex. |
| Two scheduled backups for the same cluster fire concurrently | Not possible: the cron scheduler fires each job sequentially per entry. If a backup job runs longer than its schedule interval, the next firing is skipped (standard `robfig/cron` behaviour with `WithChain(cron.SkipIfStillRunning(...))`). |
| Two scheduled backups for different clusters fire concurrently | Both run concurrently. No shared lock. |

The mutex is intentionally coarse (per cluster, not per backup type) to guarantee that a scheduled backup never runs while a pre-deploy backup or a cluster deployment is touching the same container.

#### State store writes

All state store writes go through the single `StateStore` implementation, which uses a connection pool (`pgx/v5/pgxpool`). Write operations from concurrent deployment goroutines and backup goroutines are serialised at the database level — no additional application-level lock is needed. Each operation is wrapped in its own short transaction.

#### Scheduler rebuild on manifest change

When the polling loop detects a manifest change, it rebuilds the backup scheduler (Section 12.8). The rebuild acquires a write lock on the scheduler before stopping the old instance and starting the new one. Backup goroutines that are already running at rebuild time are allowed to finish; they hold their per-cluster mutex, so the new scheduler cannot start a duplicate job for the same cluster before the running job completes.

---

## 12. Database Cluster Management

The unit the agent manages is a **database cluster** — a single running database engine instance (one container, one `postgres` process) — not a single logical database. A cluster commonly holds more than one logical database, and each logical database can grant different services different levels of access to it. Both the set of logical databases and who can access them are declared entirely on the cluster's own manifest entry (Section 9.2) — **a service's manifest entry has no database-related field at all**; the agent determines what to provision, and later what to inject into which service, purely by reading the cluster definition. Clusters are managed by the agent as a resource independent of any application stack. The agent owns the cluster container, its network, its consumers' credentials, and its backups. No cluster ever appears in an operator-authored Compose file.

### 12.1 Provisioning Model

Each `database_clusters:` entry is deployed by the agent as its own single-service Swarm stack, generated from a built-in template keyed by `engine`/`version` — not from any file in the config repo. The template defines the image, volume mount, and health check for that engine. Phase 1 supports a single template: `postgres` / `16`.

Provisioning a new cluster entry follows a sequence structurally similar to an application deployment (Section 11.3), but triggered by a change to `database_clusters:` rather than `stacks:`, and — critically — using only that cluster's own manifest entry as input. The agent never scans `stacks:` to figure out what to provision; every logical database and every grant it needs to create is already listed under `database_clusters[].databases[]` (Section 9.2):

```
1. RecordDeployment(status=pending, stack_name="<cluster name>")
2. Generate the container spec from the engine/version template
3. Execute `docker stack deploy` for the cluster's own single-service stack
4. Poll Swarm until the container reaches desired replica count and health
5. Generate the cluster's administrative credential and write it to Infisical (see Section 12.2)
6. For each entry in this cluster's own `databases[]` list, provision the logical database and its access tiers (see Section 12.2) — reading only this cluster's manifest entry, nothing else
7. UpdateDeployment(status=succeeded) + UpdateServiceState
```

Each cluster entry has its own per-name deployment lock, following the same per-stack mutex pattern used for application stacks (Section 11.5) — a cluster's own provisioning and any database-provisioning work for its logical databases cannot run concurrently.

### 12.2 Logical Database, Access Tier, and Credential Provisioning

**Administrative credential.** At cluster provisioning time (Section 12.1, step 5), the agent generates the cluster's own administrative (superuser) credential and writes it to Infisical via `SecretProvider.SetSecret()`, under the dedicated `homestead-databases` project, keyed by cluster name (e.g. `MYAPP_POSTGRES_ADMIN_URL`). This is a durable credential, not held only in agent memory — the agent must be able to re-authenticate as admin against a cluster after its own restart, both to provision logical databases (below) and to run backups (Section 12.7). It is never written into any consumer's `GetSecrets()` response and never injected into any application container — the only readers of this key are the agent's own database-provisioning and backup code paths.

**Logical database and access tiers.** For each `databases[]` entry on the cluster (Section 9.2), the agent, using the administrative credential:

1. Creates the logical database, owned by a role generated for the single `tier: owner` grantee (Postgres requires exactly one owning role — enforced by validation, Section 9.4): `CREATE ROLE <owner-role> WITH PASSWORD '<generated>' LOGIN; CREATE DATABASE <database> OWNER <owner-role>;`.
2. For every other `access` entry (`tier: read_write` or `tier: read_only`) and every `<stack>/<service>` in that tier's `grants` list, creates one dedicated role per grantee — never one shared role per tier — and applies that tier's grant set:
   - `read_write`: `CREATE ROLE <role> WITH PASSWORD '<generated>' LOGIN; GRANT CONNECT ON DATABASE <database> TO <role>; GRANT USAGE ON SCHEMA public TO <role>; GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO <role>; ALTER DEFAULT PRIVILEGES FOR ROLE <owner-role> IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO <role>;` (the `ALTER DEFAULT PRIVILEGES` clause ensures tables the owner creates later are automatically covered, without the agent re-running grants on every schema change).
   - `read_only`: identical, but every grant is `SELECT` only.
3. Writes each generated credential's connection string to Infisical via `SecretProvider.SetSecret()`, under the `homestead-databases` project, keyed by cluster, database, and grantee — one entry per `(cluster, database, stack/service)` triple. Every grantee gets its own distinct role and credential, even when two grantees share the same tier on the same database — a service's access can be revoked or rotated without touching any other service's credential (Section 12.4).

**Injection.** Provisioning is driven entirely by the cluster's own manifest entry, but *injecting* a credential into a running service still requires knowing which credentials a given service needs. At deploy time (Section 11.3), for the stack/service being deployed, the agent scans the already-parsed manifest's `database_clusters[].databases[].access[].grants` for any entry naming that `stack/service` — this is an in-memory lookup over data the agent already holds, not a re-scan of `stacks:` during cluster provisioning, so it doesn't reintroduce the coupling Section 12.1 avoids. For each match, the agent reads the corresponding credential back from Infisical via the normal `GetSecrets()` path and injects it as `<CLUSTER_NAME>_<DATABASE_NAME>_DATABASE_URL` into the consumer's container — the same injection mechanism used for manifest-declared secrets (Section 7.4).

Provisioning happens once per `(cluster, database, grantee)` triple, not on every deploy — the agent checks whether the credential already exists in Infisical before generating a new role, so redeploying a service does not rotate its credential or create a duplicate role.

### 12.3 Network Attachment

The agent creates one dedicated external Docker network per cluster, named `homestead_cluster_<cluster-name>` (e.g. `homestead_cluster_myapp-postgres`), created when the cluster is first provisioned (Section 12.1). This network is never referenced in any operator-authored Compose file.

At deploy time, for each service granted access to at least one database in a cluster (i.e., named in that cluster's `access[].grants`, Section 9.2), the agent generates a Compose overlay fragment attaching that service to the network of each cluster it was granted access to, and passes it as an additional `--compose-file` to `docker stack deploy` (Section 10.2) layered on top of the operator's own compose file. The overlay contains only `networks:` entries — the operator's compose file remains standard, unmodified Docker Compose with no homestead-specific content anywhere in the config repo.

This supersedes the per-stack `internal` network model's involvement with clusters entirely (Section 13.1 remains for app-to-app communication within a stack) and replaces the previous shared `homestead_backup` network's role in cluster connectivity (Section 13.3, revised below).

### 12.4 Lifecycle: Change Detection and Removal

The agent diffs `database_clusters:` on each manifest change using the same mechanism used for `stacks:` (Section 11.2), at three levels of granularity — cluster, logical database, and individual grant — each with different destructiveness:

**Cluster removal.** When an entire `database_clusters:` entry is removed from the manifest, the agent:

1. Runs a final backup of the entire cluster (`backup_type: pre-deploy`, same mechanism as Section 12.6) — this captures every logical database in the cluster, not just one.
2. Stops the cluster's container.
3. Removes the container's volume.

This is a deliberately destructive operation — removing a `database_clusters:` entry deletes every logical database in that cluster after one last backup, including every grantee's access to it. Operators must treat manifest removal of a cluster as equivalent to tearing down the entire database server, not as merely undeploying it.

**Logical database removal.** When one `databases[]` entry is removed from a cluster's manifest entry while the cluster itself remains, the agent runs a final backup of the *whole cluster* (a single-database backup isn't possible — Section 12.7 — so removing one database still triggers a full cluster backup as its safety net), then drops just that logical database (`DROP DATABASE`) and every role that was scoped to it. The rest of the cluster, and its other logical databases, are untouched. This is the mechanism that resolves what was Open Question 3 in Section 19 — per-consumer teardown no longer requires removing the whole cluster, because logical databases are now explicit, individually-addressable manifest entries rather than something implicitly created per consumer.

**Grant revocation.** When a single `<stack>/<service>` entry is removed from an `access[].grants` list (while the database and its other grants remain), the agent runs `REVOKE` and `DROP ROLE` for that one grantee's role, and removes the corresponding credential from Infisical. This is **not** backup-gated — revoking a grant does not touch any data, only access, so there is no data-loss risk to guard against. This can happen as part of the same manifest-change cycle that provisions new grants (Section 12.1 step 6), without waiting for a scheduled backup window.

A change to an existing cluster entry's `engine` or `version` is not supported in Phase 1 — see Section 19, Open Question 2.

### 12.5 Pre-Deploy Backup

Before any Docker operation that would restart or update a cluster container (including the destructive removal in Section 12.4), the agent runs a backup of the whole cluster. If the backup fails, the operation is aborted. The operator must investigate the backup failure before the next attempt will proceed.

The backup outcome is written to `backup_records` with `backup_type: pre-deploy`.

### 12.6 Volume Validation

Before redeploying a cluster (e.g. on a template update), the agent inspects the running container's volume mounts and compares them to the volume mapping defined by the engine template. If the mapping would change in a way that unmaps currently-existing data, the deployment is aborted with a descriptive error.

This prevents accidental data loss from a misconfigured volume mapping surviving an otherwise successful deploy.

### 12.7 Backup Architecture

**Decision: Dedicated backup container.** A homestead backup agent container runs on the `homestead_backup` Docker network (Section 13.3) and additionally joins every per-cluster network (Section 13.2), giving it direct access to all cluster containers. The main agent triggers backups by invoking commands in the backup container via `docker exec`.

```
agent (systemd) ──docker exec──▶ backup container ──TCP──▶ postgres cluster container
                                  (homestead_cluster_<name> network)
```

Backups operate at cluster granularity: for the Postgres template, this means `pg_dumpall` rather than `pg_dump` — `pg_dumpall` captures every logical database and role in the cluster in one dump, which is required since a single-database dump would silently omit any other consumer's data sharing the same cluster. A future restore workflow (see below) inherits this granularity: restoring means restoring the whole cluster, not one consumer's logical database in isolation.

**Credentials.** `pg_dumpall` requires administrative access to the cluster (it reads role definitions and every database, not just one consumer's), so the backup process reuses the cluster's own administrative credential (Section 12.2) rather than a separate limited role — the same credential is deliberately not scoped down to read-only, since the planned future restore workflow (`pg_restore`/`psql` against the same cluster) needs write access anyway, and maintaining two separate cluster-wide credentials for backup and restore would add complexity without a real isolation benefit given both already require full administrative trust. Before each backup, the agent reads the cluster's administrative credential from Infisical (Section 12.2) and passes it to the `docker exec` invocation as an environment variable on the subprocess only — the same "subprocess environment only, never persisted or logged" pattern used for deploy secrets (Section 7.4, Section 15.4). The backup container never stores the credential between invocations.

- Backup tooling lives in the backup container, not in the cluster container.
- Enables a future restore workflow via the same container and the same administrative credential.
- The backup container is deployed and bootstrapped by the agent (see Section 8.1) before any cluster backups can run, consistent with the agent-bootstrapped state store decision — the agent already owns bootstrapping Swarm infrastructure it depends on, so backup bootstrapping follows the same pattern.
- When a new cluster is provisioned (Section 12.1), the agent attaches the backup container to that cluster's new network as part of the provisioning sequence.

Rejected alternatives are recorded in Section 18.16.

### 12.8 Scheduled Backups

The agent maintains an in-memory scheduler (using a cron library, e.g., `robfig/cron`) populated from the `backup.schedule` field on each `database_clusters:` entry. On each manifest change, the scheduler is rebuilt to reflect the current manifest state.

Scheduled backup jobs run on goroutines managed by the cron scheduler, independently of the polling loop. Coordination with in-progress cluster deployments is handled via a per-cluster mutex, following the same pattern previously described per-service in Section 11.5 — a scheduled backup that cannot acquire the lock because the cluster is currently being (re)deployed is skipped for that run and recorded as `skipped` in `backup_records`.

Backup file naming convention: `<cluster_name>_<timestamp>.sql.gz`. Retention enforcement (deletion of backups older than `retention_days`) runs after each backup job completes.

---

## 13. Networking Model

### 13.1 Per-Stack Internal Networks

Each stack compose file defines an `internal` network (or similarly named network) that is scoped to that stack, used for communication between application services co-located in the same stack (e.g., an `api` service and a background `worker` service). No service outside the stack can reach services on this network. Database clusters are never on this network — see Section 13.2.

Network naming in Swarm follows the pattern `<stack_name>_<network_name>` (e.g., `myapp_internal`), preventing collisions between stacks.

### 13.2 Per-Cluster Networks

Each database cluster provisioned by the agent (Section 12.1) gets its own dedicated external Docker network, named `homestead_cluster_<cluster-name>`, created at provisioning time and persisting for the cluster's lifetime. The cluster container is the only member of this network until a consuming service is attached to it via the generated Compose overlay (Section 12.3) — regardless of how many logical databases within the cluster different consumers end up depending on, they all share the one network, since network isolation in this model is per-cluster, not per-logical-database.

This replaces the earlier single shared `homestead_backup` network for database traffic — each cluster is network-isolated from every other cluster and from every stack except the specific consumers declared in the manifest.

### 13.3 homestead_backup Network

A single external Docker network named `homestead_backup` is created by the agent on startup and persists for the lifetime of the agent. The dedicated backup container (Section 12.7) is a permanent member of this network; it is not used by application or cluster containers. The backup container additionally joins each per-cluster network (Section 13.2) as those clusters are provisioned, giving it direct access to every cluster without any cluster or application container needing to join `homestead_backup` itself.

### 13.4 Network Lifecycle Management

The agent creates the `homestead_backup` network on startup if it does not exist and does not delete it on shutdown. A per-cluster network is created when its cluster is first provisioned and removed when the cluster is removed (Section 12.4). Per-stack internal networks are created and managed by Docker Swarm as part of stack lifecycle — the agent does not manage them directly.

---

## 14. Notification Architecture

### 14.1 Phase 1 — State Store Only

All deployment outcomes and backup failures are written to the state store (`deployments`, `pipeline_events`, `backup_records`). The operator must check the portal (Phase 2) to see failures. No proactive notification in Phase 1.

### 14.2 Phase 2 — Portal Read API

The frontend portal exposes a lightweight HTTP API that the CI pipeline can query after triggering a deployment. This allows a GitHub Actions workflow to poll for deployment outcome after pushing a new image tag.

Proposed endpoint:

```
GET /api/deployments?stack=<name>&manifest_hash=<hash>
→ { "status": "succeeded" | "running" | "failed", "events": [...] }
```

The portal API is read-only and serves data directly from the state store. It does not communicate with the agent.

### 14.3 Future — Notification Provider Plugin

A `NotificationProvider` interface will be introduced in a future phase, following the same pattern as other providers. Initial implementations may include email, ntfy, or Slack webhook. Configuration will follow the same provider-selection model as other plugins.

---

## 15. Security

### 15.1 Bootstrap Credentials

Bootstrap credentials are stored in `/etc/homestead/secrets.env` (mode `0640`, owner `root:homestead`). They are loaded into the agent process environment by systemd's `EnvironmentFile` directive. They are never written to the state store, logs, or any file by the agent.

### 15.2 Systemd Hardening

The following systemd security directives are applied to the agent unit:

- `NoNewPrivileges=yes`
- `ProtectSystem=strict` with `ReadWritePaths` limited to the config clone path and backup destination.
- `PrivateTmp=yes`
- `CapabilityBoundingSet=` (no capabilities beyond what Docker socket access requires)

The agent runs as the unprivileged `homestead` user. The `homestead` user is added to the `docker` group to permit Docker socket access.

### 15.3 Docker Socket Access

Docker socket access grants effective root on the host. The agent is the only process that requires this access. The frontend portal does not have Docker socket access under any circumstances.

The Docker socket proxy pattern (to restrict which API calls can be made via the socket) is noted as a future hardening option but is not implemented in Phase 1.

### 15.4 Secret Injection Security

Resolved secrets are passed to `docker stack deploy` subprocesses via the subprocess environment only. They are not written to the manifest, to any temporary file, or to the state store. The agent does not log secret values. The resolved secret map is held in memory only for the duration of the deployment operation.

The same rule applies to the cluster administrative credential passed to the backup container's `docker exec` invocation (Section 12.7): it is set on that subprocess's environment only, for the duration of the single backup command, and is never written to disk inside the backup container or logged.

---

## 16. Frontend Portal — Phase 2 Outline

The frontend portal is a **Next.js (React)** application deployed as a Docker Swarm stack, accessible via a Cloudflare Zero Trust tunnel.

Key design constraints carried forward from the PRD:

- Read-only access to the state store via the `homestead_portal` PostgreSQL role.
- No access to Docker, the agent process, or the config repo.
- The Phase 2 API (Section 14.2) is the only write-adjacent surface — it is read from the state store, not a write path.

Implementation detail is deferred to the Phase 2 TDD.

---

## 17. Phased Delivery

| Phase | Scope | Blocking decisions |
|---|---|---|
| **Phase 1** | Backend agent: polling, secret fetching, application stack deployment, database guardrails, scheduled backups, state store writes | None |
| **Phase 2** | Frontend portal: deployment history, service state, pipeline events, CI query API | None (pending Phase 1 complete) |
| **Phase 3** | Log collection and log viewer | LogStore provider design |
| **Phase 4** | Metrics collection and dashboard | Metrics provider design |
| **Phase 5** | Multi-machine: Swarm multi-node, placement constraints, single config source | Network and storage topology for multi-node |

---

## 18. Alternatives Considered

This section documents the alternatives evaluated for each settled implementation decision, and the rationale for the choice made. It exists so that future contributors understand why a given approach was taken and can assess whether changed circumstances warrant revisiting a decision.

### 18.1 Agent Language — Go

**Selected:** Go.

| Alternative | Reason rejected |
|---|---|
| Python | Runtime dependency on the host; weaker type safety makes silent errors more likely in an orchestration process; higher memory footprint. |
| Rust | Stronger safety guarantees but steep learning curve and slow compile times create friction for iterative development on a solo project. |
| TypeScript (Node.js) | Runtime dependency; less idiomatic for systems and process-management work; no material advantage over Go for this use case. |

### 18.2 Agent Process Model — systemd service

**Selected:** systemd service running as an unprivileged user.

| Alternative | Reason rejected / deferred |
|---|---|
| Docker container + Docker socket mount | Valid pattern but requires the Docker socket to be mounted inside the container, granting effective root from within. Adding a socket proxy (e.g., `tecnativa/docker-socket-proxy`) mitigates this but adds another moving part. Deferred to a future phase once the agent behaviour is stable. |
| Docker container + socket proxy | Cleaner security model than raw socket mount; deferred for the same reason as above. |

### 18.3 Container Orchestrator — Docker Swarm

**Selected:** Docker Swarm.

| Alternative | Reason rejected |
|---|---|
| Plain Docker (agent manages rolling updates) | The agent would need to implement rolling update sequencing, health check gating, and rollback logic itself — functionality Swarm provides natively. More agent code to own with no architectural benefit. |
| Nomad | A full-featured scheduler that would replace much of the value Homestead is building, rather than complementing it. Adds significant self-hosted infrastructure overhead. |

### 18.4 State Store — PostgreSQL

**Selected:** PostgreSQL.

| Alternative | Reason rejected |
|---|---|
| SQLite | Cannot enforce read-only access at the credential level — a hard security requirement (portal access must be enforced at the database role level, not the application level). Also a poor fit if the state store is later accessed from multiple machines. |

### 18.5 Manifest Format — YAML with Docker Compose spec for stack files

**Selected:** Homestead-specific YAML index (`manifest.yml`) referencing per-stack files that conform to the Docker Compose specification.

| Alternative | Reason rejected |
|---|---|
| TOML for manifest | No strong reason to depart from the dominant format in container tooling. Operators familiar with Docker Compose, Kubernetes, and GitHub Actions already know YAML. |
| JSON for manifest | Unambiguous and machine-friendly, but verbose and lacks comment support — unsuitable for a human-edited config file. |
| Single unified manifest (all config in one file) | Would require either homestead-specific extensions to the Docker Compose spec, or a completely custom format that cannot be validated with standard compose tooling. The two-tier structure keeps compose files pure and standard. |

### 18.6 Config Repository Structure — Two-tier (index + per-stack compose files)

**Selected:** `manifest.yml` index file that references individual Docker Compose files per stack.

The two-tier structure separates homestead-specific metadata (service type, backup config, secret references) from stack deployment config (Docker Compose spec). This means compose files can be validated and reasoned about with standard tooling, and the agent reads all homestead-specific information from one well-defined location.

A flat structure (single manifest embedding all compose content) was rejected because it would either require a custom format or inline non-standard extensions into compose files.

### 18.7 Config Source — Git clone/pull

**Selected:** `git clone` / `git fetch` against the config repository.

| Alternative | Reason rejected |
|---|---|
| GitHub REST API | Well-suited for a single-file manifest but poorly suited to the two-tier structure. Tracking changes across the index and multiple compose files would require either polling each file independently (multiplying API calls) or enforcing that every compose file change also updates the index — a fragile discipline requirement. A single `git fetch` and commit SHA comparison naturally detects any change anywhere in the repository. |

### 18.8 Database Management Model — Agent-managed clusters, decoupled from stacks

**Selected:** Database **clusters** (not individual logical databases) are declared in a top-level `database_clusters:` manifest section, fully independent of stacks. Each cluster is a single agent-managed container that can host multiple named logical databases, each of which explicitly lists its own `access` tiers (`owner | read_write | read_only`) and the `<stack>/<service>` grantees for each — access is declared entirely on the cluster's manifest entry, never on the service's. The agent provisions the cluster container, its network, and a dedicated role and credential per grantee; consuming services declare nothing and receive an injected connection string scoped to whichever logical database(s) grant them access. See Section 12 for the full design. This decision supersedes an earlier iteration of this document, which co-located database services inside the same stack compose file as their consuming app (service-level `type: database` metadata, shared `homestead_backup` network for all database traffic), an intermediate iteration that modeled the manifest's unit as a single "database" rather than a cluster capable of holding several, and a second intermediate iteration where each service declared its own `database_clusters:` dependency and implicitly received a private logical database with no way to express shared or tiered access.

| Alternative | Reason rejected |
|---|---|
| Manifest unit is a single logical database, not a cluster (intermediate iteration) | Blurred the distinction between the container/engine instance the agent actually provisions and the logical databases living inside it. Made it ambiguous whether two services declaring the same manifest entry would share one database (data leakage) or get separate containers (resource waste) — modeling the cluster as the provisioned unit and the logical database as a per-consumer detail inside it resolves the ambiguity and matches how a hand-run database server actually works. |
| Service declares its own dependency, one implicit private database per consumer (second intermediate iteration) | Worked fine as long as every consumer wanted an isolated private database, but had no way to express a real requirement: multiple services (e.g. a primary app and a read-only reporting/analytics service) sharing access to the *same* logical database at different permission levels. Bolting shared access onto a service-declares-dependency model would have meant either duplicating role/permission metadata across every consuming service's entry, or introducing a second, cluster-side mechanism anyway — simpler to make the cluster's manifest entry authoritative for access from the start. |
| Service-level metadata, mixed stacks (previous decision) | Operators had to hand-author the database's Compose service block (image, volume, env vars) themselves, and every stack needing a database had to be structured with the database co-located in the same file. This directly conflicted with the goal of consumers never having to configure a database container — provisioning, credentials, and network wiring all had to be hand-written per stack. |
| `type` field as a Docker Compose extension | Would require homestead-specific extensions inside compose files, violating the requirement to use standard Docker Compose spec. |
| Separate stacks for app and database, still operator-authored | Clean agent logic (stack-level typing) but still requires operators to hand-author a full database Compose file and manage an external app-to-db network per pairing themselves — solves the co-location problem but not the "consumers shouldn't configure database containers" goal. |
| One dedicated cluster container per consumer (no multi-tenant clusters) | Simpler credential model (no per-consumer logical database inside a shared container) and stronger isolation, but multiplies the number of running database containers 1:1 with consumers, which is wasteful for a home-lab host with limited resources. Rejected in favor of one cluster serving many consumers via separate logical databases, matching the earlier "one dedicated container per app" decision at the cluster level, not the logical-database level. |
| One shared credential per access tier, instead of one per grantee | Fewer roles to create and manage, but revoking or rotating one service's access would require rotating a credential every other service on that tier also depends on, and Postgres logs/audit trails couldn't distinguish which service made a given query. Rejected in favor of one dedicated role per `(cluster, database, grantee)` triple — more roles, but each is independently revocable and auditable, consistent with how per-consumer credentials already worked before tiers existed. |

### 18.9 Secret Provider — Infisical (self-hosted)

**Selected:** Infisical, self-hosted, accessed via the Infisical REST API. Pluggable via the `SecretProvider` interface.

| Alternative | Reason rejected |
|---|---|
| HashiCorp Vault | Feature-rich and battle-tested, but operationally heavy for a home lab. Several advanced features are now BSL-licensed. Steeper learning curve. |
| Doppler | Excellent developer experience and CLI tooling, but cloud-only — fails the self-hosted-at-no-cost requirement (PRD SM-02). |

### 18.10 Backup Storage — Local attached storage

**Selected:** Local filesystem path (expected to be a mounted external drive), configurable per database service.

| Alternative | Reason deferred |
|---|---|
| Backblaze B2 (S3-compatible) | Offsite storage is valuable for disaster recovery. Deferred: adds credentials and egress dependency; out of scope for Phase 1. A future backup storage provider interface should accommodate S3-compatible targets. |
| Hybrid (local + offsite) | Best durability posture. Deferred: doubles backup configuration surface. Worth revisiting when the backup provider interface is designed. |

### 18.11 Polling Strategy — Fixed interval

**Selected:** Fixed interval (default 60s, configurable).

| Alternative | Reason rejected |
|---|---|
| Exponential backoff (always) | Adds latency to detecting a real change after a quiet period. The predictability of a fixed interval is preferred; the 60s default is acceptable for a home lab. |
| Webhook (inbound trigger) | Explicitly rejected. Adding an inbound network interface to the agent violates a core PRD security requirement (BA-01: no inbound API or network listener of any kind). |

### 18.12 Deployment Failure Handling — Retry with exponential backoff

**Selected:** Retry up to `max_retries` times (default 3) with exponential backoff, then halt and wait for the next manifest change.

| Alternative | Reason rejected |
|---|---|
| Halt immediately on first failure | Safe, but unnecessarily disruptive for transient failures (image pull timeouts, brief Swarm unavailability) that would succeed on a second attempt. |
| Alert only, keep old container running | Maximises uptime but requires an alerting channel to be useful. Deferred to the notification provider phase; not appropriate as the default Phase 1 behaviour. |

### 18.13 Frontend Framework — Next.js (React)

**Selected:** Next.js with React.

| Alternative | Reason rejected |
|---|---|
| SvelteKit | Smaller bundle, less boilerplate. React ecosystem was preferred for the breadth of dashboard and data visualisation libraries available, which are likely to matter for the log viewer and metrics dashboard in later phases. |
| Nuxt (Vue) | Smaller community than React; fewer component libraries suitable for a dashboard use case. |
| Plain HTML + HTMX | Near-zero JavaScript, extremely simple. Insufficient interactivity for the planned metrics dashboard and log viewer in later phases. |

### 18.14 Stack Deployment Method — Docker CLI (`docker stack deploy`)

**Selected for Phase 1:** Shell out to `docker stack deploy`. Migration to the Docker SDK Services API is planned for a future phase.

The CLI approach delegates all stack reconciliation logic to a well-tested implementation and reduces the scope of Phase 1. The tradeoff is a dependency on the Docker CLI binary and limited observability into what the deploy operation is actually doing.

**Long-term benefits of migrating to the Docker SDK Services API:**

- **Testability.** The Docker SDK client can be replaced with a mock or fake in unit tests. Subprocesses are significantly harder to test — they require either process-level mocking or a live Docker daemon.
- **No CLI binary dependency.** The agent would depend only on the Docker socket, not on the CLI binary being present. This matters most when the agent is containerized (planned future phase) — the image would not need to include or bind-mount the Docker CLI.
- **Typed errors and precise failure classification.** `docker stack deploy` exit codes are coarse; the text output is human-readable, not machine-readable. SDK calls return typed errors, allowing the agent to distinguish transient failures (network timeout, temporary Swarm unavailability) from permanent ones (invalid service spec) and apply retry logic accordingly.
- **Structured deployment state.** With the CLI, the agent can only parse stdout/stderr to determine what happened. The SDK provides structured, event-by-event visibility into service update progress, task state transitions, replica counts, and health check results — enabling far richer pipeline events in the state store.
- **No shell injection surface.** Building CLI arguments from manifest data (stack names, file paths) requires careful sanitisation. SDK calls use typed parameters with no injection risk.
- **Custom reconciliation control.** `docker stack deploy` is a black box. The SDK enables the agent to implement its own reconciliation loop: compare desired state (manifest) to actual Swarm state (running services), update only what changed, and produce a precise diff. This would make deployments more predictable and enable features like partial stack updates or controlled sequencing across dependent services.

### 18.15 State Store Hosting — Agent-bootstrapped

**Selected:** PostgreSQL is defined in the manifest and bootstrapped by the agent on startup if unreachable.

| Alternative | Reason rejected |
|---|---|
| Independent hosting (separate systemd service, `homestead-db.service`) | Would avoid the startup ordering problem entirely and keep the agent's infrastructure outside manifest scope, but is inconsistent with the dedicated backup container decision (Section 12.7) — that decision already commits the agent to bootstrapping Swarm infrastructure it depends on. Splitting responsibility (agent bootstraps the backup container but not the state store) adds an inconsistent operational model for no real benefit. Also requires a separate systemd unit and manual provisioning step outside the agent's own setup path. |
| Separate bootstrap script | Operationally similar to independent hosting without the systemd dependency, but still requires a manual provisioning step before the agent can run, and still splits infrastructure ownership between the agent and an external script. Rejected for the same consistency reason as independent hosting. |

### 18.16 Backup Execution — Dedicated backup container

**Selected:** A dedicated backup container on the `homestead_backup` network, bootstrapped by the agent.

| Alternative | Reason rejected |
|---|---|
| Agent-executed (`docker exec` directly into the database container) | Simpler — no additional container to manage — but does not match the originally envisioned `homestead_backup` network topology, keeps backup tooling coupled to whatever is installed in each database image, and offers no path to a future restore workflow via a shared container. Consistent state-store pairing would also have required independent PostgreSQL hosting (Section 8.1), which was rejected. |

### 18.17 Health/Status Endpoint — Local HTTP server, loopback-bound

**Selected:** The agent exposes `/health` (liveness) and `/status` (readiness detail) over HTTP bound to `127.0.0.1` (see Section 4.6).

| Alternative | Reason rejected |
|---|---|
| No health endpoint (rely on systemd process state only) | `Restart=on-failure` (Section 4.2) only detects process exit, not a live-but-stuck process (e.g., a deadlocked polling loop). A health endpoint lets systemd or an external supervisor detect and act on that failure mode. |
| Single combined endpoint | A single endpoint conflates "is the process alive" with "are all dependencies healthy." Splitting them lets a supervisor use `/health` for a restart trigger (never wants to restart-loop the agent just because the state store is briefly down) and `/status` for diagnostics/dashboards without those two concerns interfering with each other. |
| Unix domain socket instead of loopback TCP | More restrictive (no network stack involved at all), but less convenient for common tooling (`curl`, browsers, monitoring agents) that expect plain HTTP over TCP. Loopback TCP already satisfies the no-inbound-network-interface requirement (PRD BA-01) since it is unreachable off-host. |

### 18.18 Prod/Dev Review Policy — Directory split by review tier

**Selected:** Stack compose files live under `stacks/prod/` and `stacks/dev/`; `CODEOWNERS` gates `manifest.yml` and `stacks/prod/` only (see Section 9.5). The agent has no concept of environment.

| Alternative | Reason rejected |
|---|---|
| Flat `stacks/` directory with naming convention (e.g. `prod-api.yml`, `dev-api.yml`) | Achievable with CODEOWNERS glob patterns (`/stacks/prod-*.yml`), but relies on naming discipline rather than structure — a misnamed file silently gets the wrong review policy with no structural signal that anything is wrong. The directory split makes the review tier visually and structurally unambiguous. |
| Single `stacks/` directory relying on CODEOWNERS last-match-wins ordering to exempt dev files | Technically expressible (a later, more specific pattern with no owner listed overrides an earlier broader pattern), but fragile — the correctness of the whole scheme depends on entry order in one file, and a reordering or a new broad pattern added later can silently re-gate files that were meant to be exempt. Rejected in favor of a scheme where correctness doesn't depend on ordering. |
| Agent-aware `environment:` manifest field | Would let the agent apply different behavior (retry policy, notifications, guardrails) per environment in the future, but nothing in the current design needs that yet, and review-tiering itself only requires a file-path distinction, not an agent-visible one. Revisit if a real agent-behavior difference between environments emerges. |

---

## 19. Open Questions

| # | Question | Blocking |
|---|---|---|
| 1 | What S3-compatible or remote backup destination, if any, should be supported alongside local storage in a future phase? (Local-only is confirmed for Phase 1.) | Phase 2+ backup |
| 2 | How should the agent handle an in-place `engine` or `version` change to an existing `database_clusters:` entry (Section 12.4)? No migration path is defined in Phase 1 — the agent's current behavior for this case is undefined and needs a decision before it can be relied upon. | Phase 1 database cluster management, non-blocking for initial implementation of net-new clusters |
