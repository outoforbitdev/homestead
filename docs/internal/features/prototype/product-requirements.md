# Home Lab Container Deployment Platform
## Product Requirements Document

**Version:** 0.2  
**Status:** Draft — Pre-Technical Design  
**Scope:** Single home lab machine; designed to scale to multi-machine  
**Audience:** Solo operator / home lab owner

---

## 1. Overview

This document defines the requirements for a self-hosted container deployment platform for a home lab environment. The platform automates the full deployment lifecycle — from a code push to a running container — without requiring direct SSH access to the host machine. It is designed with a minimal attack surface, a pull-based architecture, clear separation between the components that perform privileged operations and those that provide visibility, and a modular plugin architecture that allows key subsystems to be swapped out without changes to core agent logic.

---

## 2. Problem Statement

The current workflow requires the operator to SSH onto the host machine and manually run a deployment script each time a new container image is ready. This is slow, error-prone, and incompatible with a CI/CD pipeline. There is no visibility into deployment history, container state, or logs without direct machine access. As the lab scales to multiple machines, manual management becomes infeasible.

---

## 3. Goals

- Enable fully automated deployments triggered by GitHub Actions with no manual SSH required.
- Eliminate inbound API exposure on the host machine by using a pull-based deployment model.
- Provide remote visibility into deployment status, container state, and logs through a read-only portal.
- Support rolling deployments with zero manual intervention.
- Design for single-machine operation today with a clear path to multi-machine scale.
- Implement a modular plugin architecture so that config, secret, log, and database provider implementations can be swapped without changes to core agent logic.
- Ensure application containers are agnostic to the secret storage solution — secrets are injected as environment variables at deploy time, not fetched by the application itself.

---

## 4. Non-Goals

- This platform is not intended to replace Kubernetes or full production orchestration tooling.
- High availability or automatic failover of the platform itself is not required.
- Multi-replica / load-balanced container deployments are out of scope for v1 but must not be architecturally precluded.
- The platform will not manage DNS, SSL certificates, or Cloudflare tunnel configuration — these are managed externally.

---

## 5. Architecture Overview

The platform consists of three primary components and two external dependencies, with strict trust boundaries between them.

### 5.1 Components

#### Backend Agent

A long-running process on the host machine responsible for all privileged operations. It has no inbound API and communicates exclusively by polling external sources for changes. The agent is built around a plugin architecture — all provider interfaces are stable contracts, and the agent core never references a concrete implementation directly.

- Polls the configured config source on a defined interval for changes to the deployment manifest.
- Deploys updated services automatically when manifest changes are detected, supporting rolling updates that replace containers without downtime.
- Fetches secrets from the configured secret provider at deploy time — application containers require no secret-provider-specific code or configuration.
- Applies a distinct deployment strategy and backup job management for database services.
- Records deployment pipeline state and events so they are accessible to the frontend portal.
- Exposes no inbound network interface of any kind.
- Designed to support multi-machine deployments in the future without architectural changes.

#### Frontend Portal

A web application providing observability into the deployment platform. Accessible remotely via a Cloudflare Zero Trust tunnel.

- Displays current container state, deployment history, and pipeline event logs.
- Eventually: displays aggregated container logs and basic metrics.
- Has read-only access to the shared database.
- Does not trigger deployments or interact with Docker in any way.

#### Shared Database

A database accessible to both the backend agent (read/write) and the frontend portal (read-only). Stores deployment pipeline state, events, and eventually log and metric data. Read-only access for the frontend must be enforced at the database credential level, not just at the application level.

### 5.2 External Dependencies

**Configuration source** (e.g. a GitHub repo). A version-controlled store containing the deployment manifest. Non-sensitive configuration lives here: image name and tag, port mappings, environment variable keys (not values), container metadata, secret provider project reference, and health check config. The backend agent polls this source on a configured interval.

**Secret store** (e.g. Infisical, self-hosted). Stores all sensitive values: database passwords, API keys, tokens. The backend agent authenticates and fetches secrets at deploy time. The operator manages secrets through the secret store's own interface.

**Container image registry** (e.g. Docker Hub). Built images are pushed here by the CI pipeline. The backend agent pulls updated images when a new version is detected in the manifest.

**Container orchestrator** (selection TBD in technical design). Manages container lifecycle on the host. Must support rolling updates that start a new container before stopping the old one, and must support placement constraints to enable future multi-machine deployments. The orchestration approach is not required to be a pluggable provider — the specific implementation is a TDD decision.

---

## 6. Plugin Architecture

The agent is built around a set of stable provider interfaces. The agent core calls only these interfaces — never a concrete implementation. Implementations are selected at startup via configuration. This allows any provider to be replaced without changes to agent logic.

### 6.1 Provider Categories

**Config provider** — reads the deployment manifest from the configured source and surfaces it to the agent in a consistent format regardless of where it is stored.

**Secret provider** — fetches secret values by key on behalf of the agent at deploy time. The agent never handles secrets beyond passing them to the container at launch.

**State store** — persists deployment events and pipeline state in a form that the frontend portal can query. The agent writes; the portal reads.

**Log store** — collects and stores container log output for later retrieval by the portal. A phase 3 concern.

### 6.2 Bootstrap Credentials

Every secret provider requires a bootstrap credential — the initial credential the agent uses to authenticate to the secret store before it can retrieve anything else. This credential cannot be stored in the secret store itself. The agent must be able to load it securely at startup from the local environment. How this credential is stored and protected is a TDD decision.

### 6.3 Secret Injection Model

Application containers must be completely agnostic to the secret storage solution. The agent is solely responsible for fetching secrets and making them available to a container at launch — no secret-provider SDK, sidecar, or configuration should be required in any application image. Switching secret providers must not require changes to any application container.

---

## 7. Deployment Flow

The following sequence describes the end-to-end flow for deploying a new version of an application.

| Step | Description |
|------|-------------|
| 1 | Developer pushes code to GitHub. A GitHub Actions workflow is triggered. |
| 2 | GitHub Actions builds the Docker image and pushes it to Docker Hub with a new tag. |
| 3 | GitHub Actions updates the deployment manifest in the configuration repository, bumping the image tag for the relevant service. |
| 4 | The backend agent, polling on its configured interval, detects the updated manifest via `ConfigProvider`. |
| 5 | The backend agent calls `SecretProvider.getSecret()` for each required secret key for the service. |
| 6 | The backend agent executes a rolling update via the container orchestrator, injecting resolved secrets as environment variables. |
| 7 | The container orchestrator performs a rolling update: the new container starts and passes its health check before the old container is terminated. |
| 8 | The backend agent writes the deployment event and outcome to the `StateStore`. |
| 9 | The frontend portal reflects the updated state on next load. |

---

## 8. Database Service Management

Database services are treated as a distinct tier from application services. The agent applies additional guardrails when deploying database changes to reduce the risk of accidental data loss. Like application services, database updates are triggered automatically by manifest changes — the operator must never need SSH access to apply a database update.

The agent must:

- Automatically back up database data before applying any update, ensuring a recovery point always exists prior to a change.
- Prevent a deployment from proceeding if it would result in data loss due to a misconfiguration (e.g. a missing or changed volume mapping).
- Manage scheduled backup jobs for each database service independently of deployments, on a configurable interval.

Secret rotation for database credentials is a nice-to-have. The exact mechanism — whether triggered manually, on a schedule, or via a manifest change — is a TDD decision.

---

## 9. Configuration Schema (Non-Sensitive)

The deployment manifest lives in the configuration source. Exact schema format is TBD in the technical design phase. Each service definition must support:

- Service name and type (`app` or `database`)
- Docker image name and tag
- Host port mapping (required for Cloudflare tunnel routing)
- Environment variable keys (values fetched from secret provider at deploy time)
- Secret provider project reference
- Health check configuration (endpoint, timeout, retries)
- Placement constraint (target node, for multi-machine)
- For `type: database`: backup schedule, backup destination, retention policy

---

## 10. Functional Requirements

### 10.1 Backend Agent

| ID | Requirement | Priority | Notes |
|----|-------------|----------|-------|
| BA-01 | Detect manifest changes from the config source and deploy updated services automatically. | Must Have | Pull-based; no inbound API or network listener of any kind. |
| BA-02 | Fetch secrets at deploy time and ensure application containers require no secret-provider-specific configuration. | Must Have | |
| BA-03 | Record deployment events, status, and outcomes so that the frontend portal can display them. | Must Have | |
| BA-04 | Deploy database services automatically on manifest change, applying additional safety guardrails. See Section 8. | Must Have | |
| BA-05 | Manage scheduled backup jobs for all database services. | Must Have | Destination and retention configurable per service; backup status visible in portal. |
| BA-06 | Support swapping any provider implementation at startup without code changes. | Must Have | Core modularity requirement. |
| BA-07 | Support multi-machine deployment via placement constraints. | Should Have | V1 may target single node only. |
| BA-08 | Collect and store container log output. | Should Have | Phase 3. |
| BA-09 | Collect and store basic container metrics. | Could Have | Phase 4. |

### 10.2 Frontend Portal

| ID | Requirement | Priority | Notes |
|----|-------------|----------|-------|
| FP-01 | Display current state of all deployed services and deployment history. | Must Have | |
| FP-02 | Display pipeline event log for each deployment. | Must Have | |
| FP-03 | Display aggregated container logs. | Should Have | Phase 3. |
| FP-04 | Display basic container metrics dashboard. | Could Have | Phase 4. |

### 10.3 Secret Management

| ID | Requirement | Priority | Notes |
|----|-------------|----------|-------|
| SM-01 | All sensitive values must be stored in the secret provider, not in the config source. | Must Have | |
| SM-02 | The secret provider must be self-hosted at no cost. | Must Have | |
| SM-03 | At multi-machine scale, a single secret provider instance must serve all agents across all nodes. | Should Have | Centralized, not replicated. |

### 10.4 Database Management

| ID | Requirement | Priority | Notes |
|----|-------------|----------|-------|
| DB-01 | Database service updates must trigger automatically on manifest change. | Must Have | Operator must never need SSH access to apply a database update. |
| DB-02 | The agent must manage scheduled backups for each database service independently of deployments. | Must Have | Destination and retention configurable per service. |

---

## 11. Security Requirements

- The backend agent must not be directly accessible from the public internet. All communication initiated by the agent is outbound — it pulls configuration and secrets, it does not receive inbound commands.
- The frontend portal must not be able to influence the backend agent's behavior. It is a read-only view of deployment state and has no mechanism to trigger deployments, modify configuration, or interact with containers.

---

## 12. Scalability Considerations

The platform is scoped to a single machine for MVP but must not paint itself into a corner. Technical decisions made now — around orchestration, state storage, secret management, and config sourcing — should be evaluated for how easily they extend to a multi-machine setup. Where a decision would make future scaling significantly harder, that tradeoff should be explicitly documented in the TDD.

---

## 13. Phased Delivery

| Phase | Name | Scope |
|-------|------|-------|
| Phase 1 | Backend Agent | Automated deployment pipeline: manifest polling, secret fetching, container deployment with rolling updates, database service tier with automatic backups. No UI. |
| Phase 2 | Frontend Portal | Read-only visibility into deployment state, service status, and deployment history. |
| Phase 3 | Observability | Container log collection and log viewer in the portal. |
| Phase 4 | Metrics | Basic container metric collection and metrics dashboard in the portal. |
| Phase 5 | Multi-Machine | Support for deploying and managing services across multiple machines from a single config source. |

---

## 14. Open Questions

- What is the exact schema and format for the deployment manifest?
- How should database services be represented in the manifest — as a separate service type, a flag on a standard service definition, or another structure? Consider the tradeoff between easy application-to-database networking and a consistent deployment/backup experience.
- What database should be used for the shared state store (PostgreSQL, SQLite, other)?
- What language/runtime should the backend agent be written in?
- What framework should the frontend portal use?
- Should the agent run as a native process (systemd service) or as a Docker container with a socket proxy? Decision should be documented in the TDD with rationale.
- How should the agent handle a deployment failure — retry with backoff, alert only, or halt and wait for the next manifest change?
- What is the polling strategy — fixed interval, or exponential backoff? Is a webhook fallback worth the added inbound surface?
- What S3-compatible storage target should be used for database backups (local NAS, Backblaze B2, other)?
- How should the agent signal backup failures — write to `StateStore` only, or also alert via an external channel?