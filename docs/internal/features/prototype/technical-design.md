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
| Database config | Service-level metadata in manifest index; Option C networking |
| Polling strategy | Fixed interval (default 60s, configurable) |
| Deployment failure | Retry with exponential backoff; N attempts (default 3, configurable) |
| Backup storage | Local attached storage |
| Backup execution | **[OPEN]** Linked to state store hosting — resolve together. See Section 12.4 |
| State store hosting | **[OPEN]** Linked to backup execution — resolve together. See Section 8.1 |
| Notification (Phase 1) | Write to state store only |
| Notification (Phase 2) | Portal exposes a read API for CI to query deployment status |
| Notification (future) | Modular notification provider plugin |
| Frontend framework | Next.js (React) — Phase 2 |
| Git authentication | SSH key (recommended); HTTPS token supported |
| Stack deploy method | `docker stack deploy` CLI for Phase 1; SDK Services API migration planned |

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
- `After=docker.service` / `Requires=docker.service` — ensures Docker is available before the agent starts.
- After the state store decision is resolved (Section 8.1), a dependency on the PostgreSQL service may be added here.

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
```

### 4.4 Startup Sequence

1. Load and validate agent configuration from `/etc/homestead/agent.yml`.
2. Validate that all required environment variables (bootstrap credentials) are present.
3. Validate that required external tools are installed (`git`, `docker`).
4. Initialise the configured providers (config, secret, state store).
5. Verify state store connectivity; apply any pending schema migrations.
6. Ensure the `homestead_backup` Docker network exists; create it if not.
7. Enter the main polling loop.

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

### 7.3 Secret Injection Model

Secrets are injected into containers as environment variables at deploy time. The agent constructs a `map[string]string` of `ENV_VAR_NAME → value` and passes this to the Docker stack deployment (see Section 10.2). Application containers declare which env vars they expect; they have no knowledge of or dependency on Infisical.

---

## 8. State Store — PostgreSQL Implementation

### 8.1 Hosting **[OPEN]**

The agent requires a running PostgreSQL instance to record deployment state. If PostgreSQL is itself managed by the agent as a Swarm stack, a startup ordering problem exists: the agent cannot record state until PostgreSQL is running, but PostgreSQL isn't running until the agent deploys it.

Three options:

**Option A — Independent hosting (recommended for Phase 1)**
PostgreSQL runs as a separately managed Docker container, started by a systemd service (`homestead-db.service`) independent of the agent. The agent's unit file declares `After=homestead-db.service`. The agent waits for PostgreSQL to be reachable on startup before proceeding. This avoids the ordering problem entirely and keeps the agent's own infrastructure outside the manifest-managed scope.

**Option B — Agent-bootstrapped**
PostgreSQL is defined in the manifest. On startup, if the state store is unreachable, the agent deploys the state store stack first (before reading any other state), initialises the schema, and then proceeds normally. Deployment events from the state store's own initial deploy are not recorded (accepted as a known gap). Adds complexity to the startup sequence.

**Option C — Separate bootstrap script**
A one-time setup script provisions PostgreSQL as a Docker container and creates the schema. The agent assumes PostgreSQL is already present and healthy. Operationally similar to Option A but without the systemd service dependency.

**Decision constraint:** This decision is linked to the backup execution model (Section 12.4) and must be resolved together with it. If backup execution uses Option A (agent `docker exec`), the state store should use Option A (independent hosting) — the agent bootstraps nothing, keeping its own infrastructure outside manifest scope. If backup execution uses Option B (dedicated backup container), the agent already owns the bootstrapping of Swarm infrastructure, and Option B (agent-bootstrapped state store) is the consistent choice. Do not resolve one without the other.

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

-- Records backup job outcomes.
CREATE TABLE backup_records (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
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

```
config-repo/
├── manifest.yml          # homestead manifest index — polled by the agent
└── stacks/
    ├── api.yml           # Docker Compose spec for the api stack
    ├── dashboard.yml     # Docker Compose spec for the dashboard stack
    └── monitoring.yml    # Docker Compose spec for the monitoring stack
```

`manifest.yml` is the only file the agent is required to parse. It references compose files by relative path. All compose files must be in the same repository.

### 9.2 Manifest Schema

```yaml
version: "1"

stacks:
  - name: myapp                        # Swarm stack name; must be unique
    compose: stacks/myapp.yml          # path relative to repo root
    services:
      api:
        type: application
        secret_project: myapp-prod     # Infisical project reference
        secrets:
          - DATABASE_URL               # env var names to fetch from secret provider
          - API_KEY
      postgres:
        type: database
        secret_project: myapp-prod
        secrets:
          - POSTGRES_PASSWORD
          - POSTGRES_USER
        backup:
          schedule: "0 2 * * *"       # cron expression (UTC)
          destination: /mnt/backup/myapp/postgres
          retention_days: 7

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

- `name` becomes the Docker Swarm stack name. Must be a valid Swarm stack name (alphanumeric, hyphens, underscores).
- `service` keys must exactly match service names in the referenced compose file.
- `type: database` triggers database guardrails on deploy (pre-deploy backup, volume validation) and registers the service for scheduled backups.
- `secret_project` can be set at the service level. A stack-level default may be added in a future schema version.
- `backup.destination` is a path on the host, expected to be a mounted external storage volume.
- `backup.schedule` follows standard cron syntax. The agent validates the expression on startup.

### 9.3 Stack Compose Files

Stack compose files conform to the **Docker Compose specification**. The agent does not modify or extend the compose spec. All homestead-specific metadata lives in `manifest.yml`.

Example stack with an application service and a co-located database service:

```yaml
# stacks/myapp.yml
services:
  api:
    image: myrepo/api:1.2.3
    environment:
      - DATABASE_URL
      - API_KEY
    ports:
      - "8080:8080"
    networks:
      - internal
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

  postgres:
    image: postgres:16
    environment:
      - POSTGRES_PASSWORD
      - POSTGRES_USER
    volumes:
      - postgres_data:/var/lib/postgresql/data
    networks:
      - internal          # reachable by api on the stack-internal network
      - homestead_backup  # reachable by the backup mechanism

volumes:
  postgres_data:

networks:
  internal:
  homestead_backup:
    external: true        # created and managed by the homestead agent
```

The `deploy.update_config.order: start-first` directive instructs Swarm to start the new container and wait for its health check to pass before stopping the old container. This is the rolling update strategy for all application services.

### 9.4 Validation

On each manifest fetch, the agent validates:

- All referenced compose file paths exist in the config repo.
- Every service key in the manifest matches a service name in the corresponding compose file.
- Every service with `type: database` is attached to the `homestead_backup` network in its compose file.
- All `backup.schedule` values are valid cron expressions.
- No two stacks share the same `name`.

Validation failures are written as a `pipeline_event` with `event_type: manifest_validation_failed` and the polling loop continues on the last valid manifest.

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
3. If a change is detected, the agent computes which stacks have changed by diffing service image tags in the new manifest against the last-deployed manifest.
4. For each changed stack, initiates a deployment (see Section 11.3).

Changed stacks are deployed concurrently up to a configurable limit (default: unbounded for Phase 1, likely low service counts).

### 11.2 Change Detection

A stack is considered changed if any of the following differ from the last deployed state:

- Any service's image tag.
- Any service's secret key list.
- The compose file content hash (computed independently from the manifest hash).

The manifest hash (git commit SHA) is stored in the state store after a successful deployment. On agent restart, the last-deployed hash is read from the state store, not from in-memory state.

### 11.3 Deployment Sequence

For each changed stack, the agent executes the following sequence, recording a `pipeline_event` at each step:

```
1.  RecordDeployment(status=pending)
2.  For each service in the stack marked type=database:
    a. ValidateVolumeMapping (abort if misconfigured — see Section 12.3)
    b. RunPreDeployBackup (abort if backup fails — see Section 12.2)
3.  GetSecrets for all services in the stack
4.  Execute `docker stack deploy`
5.  Poll Swarm until all services reach desired replica count and health
6.  UpdateDeployment(status=succeeded) + UpdateServiceState
```

If any step fails, the deployment moves to the retry logic (Section 11.4). Steps 2a and 2b are run in order and must both succeed before any Docker operation is attempted.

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

---

## 12. Database Service Management

### 12.1 Service-Level Identification

The agent identifies a service as a database service via the `type: database` field in `manifest.yml`. This identification lives entirely in the manifest — the compose file contains no homestead-specific extensions. The agent uses this to:

- Apply pre-deploy backup and volume validation steps.
- Skip rolling update semantics (database containers are updated in-place, not start-first).
- Register the service for scheduled backup jobs.
- Validate that the service is attached to the `homestead_backup` network.

### 12.2 Pre-Deploy Backup

Before any Docker operation on a stack containing a database service, the agent runs a backup for that service. If the backup fails, the deployment is aborted. The operator must investigate the backup failure before the next deployment attempt will proceed.

The backup outcome is written to `backup_records` with `backup_type: pre-deploy`.

### 12.3 Volume Validation

Before deploying a stack containing a database service, the agent inspects the running container's volume mounts and compares them to the volume mappings declared in the compose file. If a named volume that currently exists would be unmapped (or remapped to a different path) by the new deploy, the deployment is aborted with a descriptive error.

This prevents accidental data loss from a misconfigured volume mapping surviving an otherwise successful deploy.

### 12.4 Backup Architecture **[OPEN]**

Two approaches are under consideration. This decision must be made before implementing the backup subsystem.

**Option A — Agent-executed (`docker exec`)**
The homestead agent (systemd process) uses the Docker SDK to run backup commands directly inside the database container. For PostgreSQL, this is `pg_dump`. The agent streams the output to the backup destination on the local filesystem.

- The `homestead_backup` Docker network is not required for this purpose.
- Simpler — no additional container to manage.
- The agent process must have Docker socket access (already required for deployment).
- Backup tooling is whatever is installed inside the database container (standard for official database images).

```
agent (systemd) ──docker exec──▶ postgres container ──pg_dump──▶ /mnt/backup/
```

**Option B — Dedicated backup container**
A homestead backup agent container runs on the `homestead_backup` Docker network and has direct network access to all database containers on that network. The main agent triggers backups by invoking commands in the backup container via `docker exec`.

- Matches the originally envisioned networking topology.
- Backup tooling lives in the backup container, not in the database container.
- Enables a future restore workflow via the same container.
- Adds a container to manage; the backup container must be deployed before any database backups can run.

```
agent (systemd) ──docker exec──▶ backup container ──TCP──▶ postgres container
                                  (homestead_backup network)
```

**Decision constraint:** This decision is linked to the state store hosting model (Section 8.1) and must be resolved together with it. Selecting Option B here means the agent already manages bootstrapping Swarm infrastructure (the backup container), making the agent-bootstrapped state store (Section 8.1 Option B) the consistent choice. Selecting Option A here means the agent bootstraps nothing, and the independently hosted state store (Section 8.1 Option A) is the consistent choice. Both pairings are internally consistent — choose based on your preference for operational simplicity (Option A pairing) vs. having the agent fully own its runtime infrastructure (Option B pairing).

### 12.5 Scheduled Backups

The agent maintains an in-memory scheduler (using a cron library, e.g., `robfig/cron`) populated from the `backup.schedule` fields in the manifest. On each manifest change, the scheduler is rebuilt to reflect the current manifest state.

Scheduled backup jobs run independently of deployments. A scheduled backup does not block or interact with an in-progress deployment. If a backup and a deployment overlap for the same service, the backup is skipped for that run and recorded as `skipped` in `backup_records`.

Backup file naming convention: `<stack_name>_<service_name>_<timestamp>.sql.gz`. Retention enforcement (deletion of backups older than `retention_days`) runs after each backup job completes.

---

## 13. Networking Model

### 13.1 Per-Stack Internal Networks

Each stack compose file defines an `internal` network (or similarly named network) that is scoped to that stack. Services within the same stack (e.g., `api` and `postgres`) communicate over this network. No service outside the stack can reach services on this network.

Network naming in Swarm follows the pattern `<stack_name>_<network_name>` (e.g., `myapp_internal`), preventing collisions between stacks.

### 13.2 homestead_backup Network

A single external Docker network named `homestead_backup` is created by the agent on startup and persists for the lifetime of the agent. All services declared as `type: database` in the manifest are attached to this network in their compose files.

In Option A (Section 12.4), this network is available for future use (e.g., a backup container, restore tooling) but is not used by the backup process in Phase 1. In Option B, the backup container joins this network.

### 13.3 Network Lifecycle Management

The agent creates the `homestead_backup` network on startup if it does not exist. The agent does not delete it on shutdown. Per-stack internal networks are created and managed by Docker Swarm as part of stack lifecycle — the agent does not manage them directly.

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
| **Phase 1** | Backend agent: polling, secret fetching, application stack deployment, database guardrails, scheduled backups, state store writes | State store hosting (8.1), Backup execution model (12.4) |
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

### 18.8 Database Networking — Option C (service-level metadata, mixed stacks)

**Selected:** Service-level `type: database` field in the manifest index; app and database services co-located in the same stack compose file; database services attached to a shared `homestead_backup` network.

| Alternative | Reason rejected |
|---|---|
| Option A: `type` field as a Docker Compose extension | Would require homestead-specific extensions inside compose files, violating the requirement to use standard Docker Compose spec. |
| Option B: Separate stacks for app and database | Clean agent logic (stack-level typing) but requires operators to maintain two compose files per logical application and manage an external app-to-db network per stack pair. More operational overhead with limited benefit over Option C. |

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

---

## 19. Open Questions

| # | Question | Blocking |
|---|---|---|
| 1 | **State store hosting + Backup execution model** (Sections 8.1 and 12.4): These decisions are linked and must be resolved together. Option A pairing: agent `docker exec` backups + independently hosted PostgreSQL. Option B pairing: dedicated backup container + agent-bootstrapped PostgreSQL. See each section for full detail. | Phase 1 startup sequence and backup subsystem |
| 2 | What S3-compatible or remote backup destination, if any, should be supported alongside local storage in a future phase? (Local-only is confirmed for Phase 1.) | Phase 2+ backup |
| 3 | Should the agent expose a local health/status endpoint (e.g., on localhost only) to allow systemd or a monitoring tool to check liveness? | Not blocking for Phase 1 |
