-- THE METHOD'S OWN WORST CASE: Redis unavailable.
--
--   Get-Content scripts\redischeck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- WHY THIS EXPERIMENT WAS MISSING FROM THE LIST, AND WHY IT MATTERS MOST
--
-- The method's central claim is that the Redis-sourced signals keep reporting
-- when the Postgres-sourced heartbeat has gone quiet, because they are
-- maintained outside the channel that failed. That is true, and measured.
--
-- But S1 and S2 are not independent of EACH OTHER. They share one dependency.
-- Pause Redis and two of the three signals die in the same instant, leaving
-- only A1 -- which [01] already showed is the weakest of the three and is
-- itself Postgres-sourced.
--
-- So this is the symmetric failure to the Postgres pause, and it is the one
-- that threatens the METHOD rather than the baseline. A paper that measures
-- only the Postgres side has tested the baseline's weakness and not its own.
-- Whatever this returns goes in the paper; if it is bad, it is a stated limit.
--
-- Note what does NOT happen: with Redis down the reclaimer's XAutoClaim fails,
-- so no recovery is attempted at all and the baseline is again accidentally
-- safe. As with the Postgres pause, the interesting moment is the resume.
--
-- HOW TO RUN
--   3 workers, load running, then:
--       docker pause pii-test-redis     (hold 180s)
--       docker unpause pii-test-redis
--   Postgres stays up throughout, so unlike pausecheck the sample table keeps
--   being written and this script sees the whole window.

\echo '== 0. the window: sweeps where Redis could not be seen at all =='
\echo '   consumer_seen false across every worker at once is the signature.'
\echo '   A single worker with consumer_seen false is something else entirely.'

DROP TABLE IF EXISTS rpause;

CREATE TEMP TABLE rpause AS
WITH per_sweep AS (
  SELECT observed_at,
         count(*)                                   AS workers,
         count(*) FILTER (WHERE consumer_seen)      AS seen
  FROM worker_signal_samples
  GROUP BY observed_at
),
dark AS (
  SELECT observed_at FROM per_sweep WHERE seen = 0 AND workers > 0
)
SELECT min(observed_at) AS redis_dark_from,
       max(observed_at) AS redis_dark_to,
       count(*)         AS dark_sweeps,
       round(extract(epoch FROM max(observed_at) - min(observed_at)), 1) AS dark_seconds
FROM dark;

SELECT * FROM rpause;

\echo ''
\echo '== 1. WHAT SURVIVED: signal availability through the outage =='
\echo '   this is the result. A1 is the only column that should still be true,'
\echo '   and heartbeat_age should stay healthy because Postgres never went'
\echo '   down -- which is precisely the point: the heartbeat is FINE and two of'
\echo '   three signals are gone.'
SELECT s.observed_at,
       CASE WHEN s.observed_at < r.redis_dark_from THEN '1 before'
            WHEN s.observed_at > r.redis_dark_to   THEN '3 after'
            ELSE '2 DURING' END                      AS phase,
       s.worker_id,
       s.heartbeat_age_ms,
       s.consumer_seen,
       s.consumer_idle_ms,
       (s.consumer_idle_ms <= 5100)                  AS s1_alive,
       s.diff_valid,
       (s.acked_since_last > 0)                      AS s2_alive,
       s.last_completion_age_ms,
       (s.last_completion_age_ms <= 15000)           AS a1_alive
FROM worker_signal_samples s, rpause r
WHERE s.observed_at BETWEEN r.redis_dark_from - interval '60 seconds'
                        AND r.redis_dark_to   + interval '60 seconds'
ORDER BY s.observed_at, s.worker_id;

\echo ''
\echo '== 2. summarised: how much coverage is left when Redis is gone =='
\echo '   all_dark here is the number that matters. Every sweep in that column'
\echo '   is a worker the method cannot say anything about, while the BASELINE'
\echo '   can still see its heartbeat perfectly. If this is large, the honest'
\echo '   finding is that the method is less robust than the rule it replaces'
\echo '   under this particular failure, and the paper says so.'
SELECT CASE WHEN s.observed_at < r.redis_dark_from THEN '1 before'
            WHEN s.observed_at > r.redis_dark_to   THEN '3 after'
            ELSE '2 DURING' END                                   AS phase,
       count(*)                                                   AS sweeps,
       count(*) FILTER (WHERE s.consumer_seen)                    AS redis_seen,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100)         AS s1_alive,
       count(*) FILTER (WHERE s.acked_since_last > 0)             AS s2_alive,
       count(*) FILTER (WHERE s.last_completion_age_ms <= 15000)  AS a1_alive,
       count(*) FILTER (WHERE s.heartbeat_age_ms <= 30000)        AS heartbeat_fresh,
       count(*) FILTER (WHERE s.consumer_idle_ms > 5100
                        AND s.acked_since_last = 0
                        AND (s.last_completion_age_ms IS NULL
                             OR s.last_completion_age_ms > 15000)) AS all_dark
FROM worker_signal_samples s, rpause r
WHERE s.observed_at BETWEEN r.redis_dark_from - interval '2 minutes'
                        AND r.redis_dark_to   + interval '2 minutes'
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 3. did anything get recovered, and was it right? =='
SELECT e.event_type, e.occurred_at, e.job_id
FROM event_envelopes e, rpause r
WHERE e.event_type IN ('task.recovery_started', 'task.recovery_deferred_by_signals',
                       'redis.unavailable')
  AND e.occurred_at BETWEEN r.redis_dark_from - interval '2 minutes'
                        AND r.redis_dark_to   + interval '3 minutes'
ORDER BY e.occurred_at;

\echo ''
\echo '== 4. message loss check: did the group survive the pause? =='
\echo '   a paused Redis should lose nothing. Jobs stuck in Claimed/Started'
\echo '   long after the resume would mean the stream or group did not recover.'
SELECT status, count(*) AS n,
       min(started_at) AS first, max(started_at) AS last
FROM attempts WHERE deleted_at IS NULL
GROUP BY status ORDER BY status;
