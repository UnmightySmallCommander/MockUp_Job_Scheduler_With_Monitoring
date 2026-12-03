-- Did the fixed rule recover work from a worker that was alive?
--
--   Get-Content scripts\hangcheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- The hang run is the one measurement the heartbeat-suppression run could not
-- make. There, no message of the injected worker ever reached GATE 1
-- (XAutoClaim MinIdle=120s on MESSAGE age), so the stale heartbeat was never
-- consulted and no recovery decision was taken. A hung handler fixes that: it
-- holds its message forever, so the message crosses 120s while the worker is
-- still polling, acking and executing other work.
--
-- What should then happen, step by step:
--
--   1. XAutoClaim surfaces the hung message (GATE 1 passes: 120s idle)
--   2. AttemptOwnerGone finds the heartbeat 30s+ stale (GATE 2 passes)
--   3. PlanRecovery returns Recover
--   4. a second attempt is created for a job whose first attempt is STILL
--      RUNNING inside a live process
--
-- Step 4 is the fencing problem, observable. prepareRecovery has declared the
-- worker gone and has no authority over its goroutine.
--
-- The recovery is located by its structural signature -- a job with more than
-- one attempt -- so nothing has to be typed in and a contaminated database
-- does not matter: other recoveries in the table are CORRECT ones, against
-- workers that really are gone, and they are listed separately in Q6.

\echo '== 1. every job with more than one attempt: these are the recoveries =='
SELECT a.job_id,
       a.worker_id,
       a.status,
       a.started_at,
       a.finished_at,
       row_number() OVER (PARTITION BY a.job_id ORDER BY a.started_at) AS attempt_no
FROM attempts a
WHERE a.deleted_at IS NULL
  AND a.job_id IN (SELECT job_id FROM attempts
                   WHERE deleted_at IS NULL
                   GROUP BY job_id HAVING count(*) > 1)
ORDER BY a.job_id, a.started_at;

\echo ''
\echo '== 2. the one being analysed: most recent recovery =='

DROP TABLE IF EXISTS hang;

CREATE TEMP TABLE hang AS
WITH multi AS (
  SELECT job_id,
         count(*)        AS n_attempts,
         min(started_at) AS first_started,
         max(started_at) AS last_started
  FROM attempts
  WHERE deleted_at IS NULL
  GROUP BY job_id
  HAVING count(*) > 1
),
pick AS (
  SELECT * FROM multi ORDER BY last_started DESC LIMIT 1
)
SELECT p.job_id,
       p.n_attempts,
       p.first_started,
       p.last_started,
       -- the instant the decision was taken. The event is authoritative; the
       -- second attempt's start is the fallback if events are not being written.
       COALESCE((SELECT min(e.occurred_at) FROM event_envelopes e
                 WHERE e.job_id = p.job_id
                   AND e.event_type = 'task.recovery_started'),
                p.last_started)                                  AS recovery_at,
       (SELECT a.worker_id FROM attempts a
        WHERE a.job_id = p.job_id AND a.deleted_at IS NULL
        ORDER BY a.started_at LIMIT 1)                           AS original_worker,
       (SELECT a.worker_id FROM attempts a
        WHERE a.job_id = p.job_id AND a.deleted_at IS NULL
        ORDER BY a.started_at DESC LIMIT 1)                      AS recovered_by,
       (SELECT a.status FROM attempts a
        WHERE a.job_id = p.job_id AND a.deleted_at IS NULL
        ORDER BY a.started_at LIMIT 1)                           AS original_status
FROM pick p;

\echo '   original_status = Started means the first attempt is STILL RUNNING.'
\echo '   That is the duplicate: two attempts live at once, the detector having'
\echo '   no authority to stop the first.'
SELECT * FROM hang;

\echo ''
\echo '== 3. the event trail for that job, in order =='
SELECT e.event_type, e.occurred_at,
       round(extract(epoch FROM e.occurred_at - h.first_started), 1) AS sec_after_first_claim
FROM event_envelopes e, hang h
WHERE e.job_id = h.job_id
ORDER BY e.occurred_at;

\echo ''
\echo '== 4. how stale was the heartbeat when the decision was taken? =='
\echo '   this is GATE 2. Over 30s means AttemptOwnerGone returned true.'
SELECT h.original_worker,
       max(hb.occurred_at)                                                  AS last_heartbeat_before,
       h.recovery_at,
       round(extract(epoch FROM h.recovery_at - max(hb.occurred_at)), 1)    AS stale_seconds
FROM worker_heartbeats hb, hang h
WHERE hb.worker_id = h.original_worker
  AND hb.occurred_at <= h.recovery_at
GROUP BY h.original_worker, h.recovery_at;

\echo ''
\echo '== 5. THE RESULT: what the signals said at that exact moment =='
\echo '   the fixed rule declared this worker gone. Every row where s1/s2/a1 is'
\echo '   true is the evidence that was available and unused.'
SELECT s.observed_at,
       round(extract(epoch FROM s.observed_at - h.recovery_at))::int AS sec_from_recovery,
       s.heartbeat_age_ms,
       s.consumer_idle_ms,
       (s.consumer_idle_ms <= 5100)              AS s1_alive,
       s.acked_since_last,
       (s.acked_since_last > 0)                  AS s2_alive,
       s.last_completion_age_ms,
       (s.last_completion_age_ms <= 15000)       AS a1_alive,
       s.pending_count,
       s.running_attempts,
       s.fleet_silent_count
FROM worker_signal_samples s, hang h
WHERE s.worker_id = h.original_worker
  AND s.observed_at BETWEEN h.recovery_at - interval '90 seconds'
                        AND h.recovery_at + interval '90 seconds'
ORDER BY s.observed_at;

\echo ''
\echo '== 6. all recoveries in the table, hung job separated from the rest =='
\echo '   the others are CORRECT recoveries against workers that really were'
\echo '   gone -- leftovers from earlier runs on an uncleaned database. They do'
\echo '   not contaminate the result above, which is one named job.'
SELECT CASE WHEN e.job_id = (SELECT job_id FROM hang) THEN 'the hung job'
            ELSE 'other (earlier runs)' END AS which,
       e.event_type,
       count(*)          AS n,
       min(e.occurred_at) AS first,
       max(e.occurred_at) AS last
FROM event_envelopes e
WHERE e.event_type IN ('task.recovery_started', 'attempt.duplicate_detected')
GROUP BY 1, 2 ORDER BY 1, 2;

\echo ''
\echo '== 7. attempts still open right now =='
\echo '   the hung handler should appear here, Started and ageing, for as long'
\echo '   as the worker process is alive.'
SELECT job_id, worker_id, status, started_at,
       round(extract(epoch FROM now() - started_at))::int AS open_for_seconds
FROM attempts
WHERE deleted_at IS NULL AND status IN ('Claimed', 'Started')
ORDER BY started_at;

\echo ''
\echo '== 8. abandoned attempts =='
SELECT worker_id, count(*) AS abandoned, min(finished_at) AS first, max(finished_at) AS last
FROM attempts WHERE status = 'Abandoned' AND deleted_at IS NULL
GROUP BY worker_id ORDER BY worker_id;
