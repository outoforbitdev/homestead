-- DROP OWNED BY is database-scoped but still errors if the role does not
-- exist at all in this cluster (e.g. rolling back a partially-applied up
-- migration that never reached CREATE ROLE), so guard it.
DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'homestead_portal') THEN
        EXECUTE 'DROP OWNED BY homestead_portal';
    END IF;
END
$$;
DROP ROLE IF EXISTS homestead_portal;
DROP TABLE IF EXISTS backup_records;
DROP TABLE IF EXISTS service_state;
DROP TABLE IF EXISTS pipeline_events;
DROP TABLE IF EXISTS deployments;
