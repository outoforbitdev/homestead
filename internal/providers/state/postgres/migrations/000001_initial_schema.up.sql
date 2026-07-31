CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Tracks each deployment attempt for a service.
CREATE TABLE deployments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    stack_name      TEXT NOT NULL,
    service_name    TEXT NOT NULL,
    manifest_hash   TEXT NOT NULL,
    image           TEXT NOT NULL,
    status          TEXT NOT NULL,
    retry_count     INT NOT NULL DEFAULT 0,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

-- Individual events within a deployment, or a manifest-level event with no
-- associated deployment (deployment_id NULL), e.g. manifest_validation_failed.
CREATE TABLE pipeline_events (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    deployment_id   UUID REFERENCES deployments(id),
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
    status          TEXT NOT NULL,
    last_deployed_at TIMESTAMPTZ,
    PRIMARY KEY (stack_name, service_name)
);

-- Records backup job outcomes, keyed by cluster name.
CREATE TABLE backup_records (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    cluster_name    TEXT NOT NULL,
    backup_type     TEXT NOT NULL,
    status          TEXT NOT NULL,
    destination     TEXT NOT NULL,
    size_bytes      BIGINT,
    error_message   TEXT,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);

-- Portal read-only role (technical-design.md Section 8.3). Created with no
-- password: an operator must ALTER ROLE ... PASSWORD '...' before Phase 2
-- can use it. Nothing in Phase 1 depends on the role being able to log in.
--
-- Roles live at the PostgreSQL cluster level, not per-database, so this
-- must be guarded: an operator may have already created this role
-- following technical-design.md Section 8.3's own example, or a second
-- Homestead database may share this cluster.
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'homestead_portal') THEN
        CREATE ROLE homestead_portal LOGIN;
    END IF;
END
$$;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO homestead_portal;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO homestead_portal;
