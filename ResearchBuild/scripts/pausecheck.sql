-- CORRELATED SILENCE: pausing Postgres, and the stampede when it comes back.
--
--   Get-Content scripts\pausecheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- WHAT THIS EXPERIMENT IS ACTUALLY ABOUT
--
-- The obvious reading -- "the detector goes blind for every worker at once" --
-- is not where the damage is. DURING the pause the reclaimer is equally blind:
-- attemptOwnerGone reads Postgres, fails, and returns false, so PlanRecovery
-- returns Wait and nothing is recovered. The baseline is accidentally safe.
--
-- The damage is on RESUME. Postgres comes back and the reclaimer wakes up to a
-- fleet where EVERY worker's last heartbeat is as old as the pause. If the
-- pause lasted longer than 120s, every in-flight message has also aged past
-- GATE 1. Both gates then pass for every worker simultaneously, and the
-- reclaimer recovers from the entire fleet at once while every worker is alive
-- and still working.
--
-- That is the stampede, and suppressing it is the correlated-silence veto's
-- entire reason for existing. The veto's input is: the heartbeat channel is
-- silent for EVERYONE while the Redis channel says everyone is fine. No single
-- worker's signals can distinguish that from its own death; only the ratio can.
--
-- REQUIREMENTS, or this run means nothing:
--   - at least 3 workers. On a smaller fleet fleet_silent/fleet_size is
--     degenerate (see worklog [06] finding 3).
--   - pause longer than 120s, or GATE 1 never opens and there is no stampede
--     to measure. 180s is a reasonable first try.
--   - the file mirror enabled (it is, by default) -- the only record of what
--     happened DURING the pause is signal-samples.jsonl, because the table
--     cannot be written while Postgres is paused. Analyse that separately.

\echo '== 0. the pause: a gap that hit every worker at once =='

DROP TABLE IF EXISTS pause;

CREATE TEMP TABLE pause AS
WITH g AS (
  SELECT h.worker_id,
         h.occurred_at                                                    AS gap_end,
         lag(h.occurred_at) OVER (PARTITION BY h.worker_id
                                  ORDER BY h.occurred_at)                 AS gap_start
  FROM worker_heartbeats h
),
gaps AS (
  SELECT worker_id, gap_start, gap_end
  FROM g
  WHERE gap_start IS NOT NULL
    AND gap_end - gap_start BETWEEN interval '30 seconds' AND interval '20 minutes'
),
-- a correlated pause shows as overlapping gaps on 3 or more components at once
clusters AS (
  SELECT a.gap_start, a.gap_end, count(DISTINCT b.worker_id) AS components_affected
  FROM gaps a
  JOIN gaps b ON b.gap_start < a.gap_end AND b.gap_end > a.gap_start
  GROUP BY a.gap_start, a.gap_end
)
SELECT min(gap_start) AS pause_start,
       max(gap_end)   AS pause_end,
       max(components_affected) AS components_affected,
       round(extract(epoch FROM max(gap_end) - min(gap_start)), 1) AS pause_seconds
FROM clusters
WHERE components_affected >= 3
  AND gap_end = (SELECT max(gap_end) FROM clusters WHERE components_affected >= 3);

\echo '   components_affected counts every component that went silent together,'
\echo '   workers and reclaimer alike. Under 3 means this was not a shared'
\echo '   failure and the rest of this script does not apply.'
SELECT * FROM pause;

\echo ''
\echo '== 1. per component: how stale was each one on resume? =='
\echo '   every one of these was ALIVE the whole time. This column is what the'
\echo '   reclaimer saw the instant Postgres came back.'
SELECT h.worker_id,
       max(h.occurred_at) FILTER (WHERE h.occurred_at <= p.pause_start) AS last_before,
       min(h.occurred_at) FILTER (WHERE h.occurred_at >= p.pause_end)   AS first_after,
       round(extract(epoch FROM
             min(h.occurred_at) FILTER (WHERE h.occurred_at >= p.pause_end)
           - max(h.occurred_at) FILTER (WHERE h.occurred_at <= p.pause_start)), 1) AS silent_seconds
FROM worker_heartbeats h, pause p
GROUP BY h.worker_id ORDER BY h.worker_id;

\echo ''
\echo '== 2. THE STAMPEDE: recoveries in the two minutes after resume =='
\echo '   each one is an incorrect recovery against a live worker. The count is'
\echo '   the headline number of this experiment.'
SELECT e.event_type, e.occurred_at, e.job_id,
       round(extract(epoch FROM e.occurred_at - p.pause_end), 1) AS sec_after_resume
FROM event_envelopes e, pause p
WHERE e.event_type IN ('task.recovery_started', 'task.recovery_deferred_by_signals')
  AND e.occurred_at BETWEEN p.pause_end - interval '30 seconds'
                        AND p.pause_end + interval '3 minutes'
ORDER BY e.occurred_at;

\echo ''
\echo '== 3. counted, and how many produced a real duplicate =='
\echo '   duplicate = two attempts on one job AND the first one went on to'
\echo '   finish anyway. That is work actually performed twice.'
WITH recovered AS (
  SELECT DISTINCT e.job_id
  FROM event_envelopes e, pause p
  WHERE e.event_type = 'task.recovery_started'
    AND e.occurred_at BETWEEN p.pause_end - interval '30 seconds' AND p.pause_end + interval '3 minutes'
),
pairs AS (
  SELECT a.job_id,
         count(*)                                               AS attempts,
         count(*) FILTER (WHERE a.status = 'Succeeded')          AS succeeded,
         min(a.worker_id) FILTER (WHERE a.deleted_at IS NULL)    AS a_worker
  FROM attempts a
  WHERE a.deleted_at IS NULL AND a.job_id IN (SELECT job_id FROM recovered)
  GROUP BY a.job_id
)
SELECT count(*)                                      AS jobs_recovered,
       count(*) FILTER (WHERE attempts > 1)           AS jobs_with_two_attempts,
       count(*) FILTER (WHERE succeeded > 1)          AS jobs_executed_twice,
       sum(succeeded) FILTER (WHERE succeeded > 1)    AS duplicate_completions
FROM pairs;

\echo ''
\echo '== 4. what the veto would have seen, on the sweeps around resume =='
\echo '   fleet_silent_count / fleet_size is the ratio. Near 1.0 across the'
\echo '   whole fleet with Redis still answering is the correlated signature.'
\echo '   NOTE: during the pause no rows exist here at all -- Postgres could not'
\echo '   be written. Those sweeps are in signal-samples.jsonl, marked'
\echo '   "degraded". This query only sees before and after.'
SELECT s.observed_at,
       round(extract(epoch FROM s.observed_at - p.pause_end))::int AS sec_from_resume,
       s.worker_id,
       s.heartbeat_age_ms,
       s.fleet_size,
       s.fleet_silent_count,
       round(s.fleet_silent_count::numeric / NULLIF(s.fleet_size, 0), 2) AS silent_ratio,
       (s.consumer_idle_ms <= 5100) AS s1_alive,
       (s.acked_since_last > 0)     AS s2_alive
FROM worker_signal_samples s, pause p
WHERE s.observed_at BETWEEN p.pause_start - interval '60 seconds'
                        AND p.pause_end   + interval '3 minutes'
ORDER BY s.observed_at, s.worker_id;

\echo ''
\echo '== 5. the gap in the sample table itself, stated plainly =='
\echo '   sweeps_missing is how many 15s sweeps produced no row. Each one is a'
\echo '   degraded record in the JSONL mirror instead.'
SELECT round(extract(epoch FROM p.pause_end - p.pause_start) / 15.0)::int AS sweeps_expected_in_pause,
       count(DISTINCT s.observed_at)                                      AS sweeps_recorded_in_pause
FROM pause p
LEFT JOIN worker_signal_samples s
       ON s.observed_at > p.pause_start AND s.observed_at < p.pause_end
GROUP BY p.pause_start, p.pause_end;
