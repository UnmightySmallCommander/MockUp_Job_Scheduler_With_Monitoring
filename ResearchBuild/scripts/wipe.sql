-- Clear all experiment data. Stop every process first.
--
--   Get-Content scripts\wipe.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- Skips tables that do not exist rather than failing the whole statement, so
-- it survives the schema differing from what anyone remembers.
--
-- Deliberately NOT truncated, because they are configuration rather than
-- experiment output and are reloaded from disk at startup:
--   pii_policies, policy_activations, policy_revisions
--   schedule_definitions, schedule_occurrences, schedule_projections,
--   schedule_snapshots
-- Add them below if you want a genuinely empty database.

DO $$
DECLARE
    t    text;
    done int := 0;
BEGIN
    FOREACH t IN ARRAY ARRAY[
        'tasks',
        'attempts',
        'event_envelopes',
        'run_projections',
        'execution_artifacts',
        'pii_records',
        'pii_vaults',
        'monitoring_annotations',
        'monitoring_healths',
        'alerts',
        'notifications',
        'audit_records',
        'workers',
        'worker_heartbeats',
        'queue_healths',
        'execution_chains',
        'chain_summaries',
        'component_instances',
        'worker_signal_samples'
    ]
    LOOP
        IF to_regclass(t) IS NOT NULL THEN
            EXECUTE format('TRUNCATE TABLE %I RESTART IDENTITY CASCADE', t);
            RAISE NOTICE 'truncated %', t;
            done := done + 1;
        ELSE
            RAISE NOTICE 'skipped % (does not exist)', t;
        END IF;
    END LOOP;
    RAISE NOTICE '% tables truncated', done;
END $$;

\echo ''
\echo '== what is left =='
SELECT relname AS table_name, n_live_tup AS approx_rows
FROM pg_stat_user_tables
WHERE n_live_tup > 0
ORDER BY n_live_tup DESC;
