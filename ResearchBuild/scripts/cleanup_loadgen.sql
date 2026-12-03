-- Remove everything a loadgen run created, and nothing else.
--
--   Get-Content scripts\cleanup_loadgen.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- This database is shared with the real project, so nothing here touches a row
-- unless it belongs to a task named 'loadgen-%'. Do not replace any of this
-- with a bare TRUNCATE on tasks or attempts.
--
-- To delete one run only, change the LIKE to 'loadgen-<seed>-%'.

BEGIN;

CREATE TEMP TABLE _doomed ON COMMIT DROP AS
SELECT job_id FROM tasks WHERE task_name LIKE 'loadgen-%';

\echo '== about to delete =='
SELECT (SELECT count(*) FROM _doomed)                                               AS tasks,
       (SELECT count(*) FROM attempts        WHERE job_id    IN (SELECT job_id FROM _doomed)) AS attempts,
       (SELECT count(*) FROM event_envelopes WHERE job_id    IN (SELECT job_id FROM _doomed)) AS events,
       (SELECT count(*) FROM tasks           WHERE task_name NOT LIKE 'loadgen-%')  AS tasks_kept;

DELETE FROM event_envelopes      WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM attempts             WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM run_projections      WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM execution_artifacts  WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM pii_records          WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM pii_vaults           WHERE job_id     IN (SELECT job_id FROM _doomed);
DELETE FROM monitoring_annotations WHERE subject_id IN (SELECT job_id FROM _doomed);
DELETE FROM alerts               WHERE subject_id IN (SELECT job_id FROM _doomed);
DELETE FROM audit_records        WHERE subject_id IN (SELECT job_id FROM _doomed);
DELETE FROM tasks                WHERE job_id     IN (SELECT job_id FROM _doomed);

COMMIT;

\echo ''
\echo '== signal samples: research-only table, safe to clear outright =='
TRUNCATE TABLE worker_signal_samples RESTART IDENTITY;

\echo ''
\echo '== left behind =='
SELECT (SELECT count(*) FROM tasks)                 AS tasks,
       (SELECT count(*) FROM attempts)              AS attempts,
       (SELECT count(*) FROM worker_signal_samples) AS samples;

\echo ''
\echo 'Redis still holds the stream and the consumer group. To clear those too:'
\echo '  docker exec -it pii-test-redis redis-cli -a <password> DEL tasks:stream'
\echo 'Leave it alone if the real project is using the same Redis.'
