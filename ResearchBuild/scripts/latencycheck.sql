-- HOW LONG DOES THE BASELINE TAKE TO RECOVER, AND FROM WHAT?
--
--   Get-Content scripts\latencycheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- WHY THIS EXPERIMENT WAS MISSING
--
-- Exactly one latency measurement exists so far: 130s from claim to recovery,
-- from a single job in one run. Any claim the paper makes about the method's
-- effect on recovery latency -- including the claim that it does NOT make it
-- worse, which is the null result the leave-one-out arms exist to establish --
-- needs a distribution, not a data point.
--
-- It also separates two quantities that are easy to conflate, and that worklog
-- entry 41 already got wrong once:
--
--   DETECTION latency  = last heartbeat        -> recovery decision
--                        bounded below by the 30s freshness window
--   RECOVERY latency   = message first claimed -> recovery decision
--                        bounded below by the 120s idle threshold + 15s poll
--
-- The second is the one a user feels. The first is the one the 30s governs. In
-- the baseline they are in series, and the 120s dominates -- which is why
-- adapting the 30s alone could never have improved anything (worklog [00]).
--
-- Run this on any database that contains recoveries. More SIGKILLs give a
-- better distribution; 5 or more is worth having.

\echo '== 1. every recovery, both latencies side by side =='
WITH rec AS (
  SELECT e.job_id, min(e.occurred_at) AS recovery_at
  FROM event_envelopes e
  WHERE e.event_type = 'task.recovery_started'
  GROUP BY e.job_id
),
first_attempt AS (
  SELECT DISTINCT ON (a.job_id) a.job_id, a.worker_id, a.started_at, a.claimed_at, a.status
  FROM attempts a WHERE a.deleted_at IS NULL
  ORDER BY a.job_id, a.started_at
)
SELECT r.job_id,
       f.worker_id                                                     AS original_worker,
       f.status                                                        AS original_final_status,
       r.recovery_at,
       round(extract(epoch FROM r.recovery_at - f.started_at), 1)       AS recovery_latency_s,
       round(extract(epoch FROM r.recovery_at
             - (SELECT max(h.occurred_at) FROM worker_heartbeats h
                WHERE h.worker_id = f.worker_id AND h.occurred_at <= r.recovery_at)), 1)
                                                                        AS detection_latency_s
FROM rec r JOIN first_attempt f ON f.job_id = r.job_id
ORDER BY r.recovery_at;

\echo ''
\echo '== 2. the distribution =='
\echo '   detection_latency should sit at or above 30s and is governed by the'
\echo '   freshness window. recovery_latency should sit at or above 120s and is'
\echo '   governed by the message idle threshold plus the 15s poll. If the'
\echo '   second is not roughly 120-135s plus the job duration, something other'
\echo '   than GATE 1 is deciding when recovery happens.'
WITH rec AS (
  SELECT e.job_id, min(e.occurred_at) AS recovery_at
  FROM event_envelopes e WHERE e.event_type = 'task.recovery_started' GROUP BY e.job_id
),
f AS (
  SELECT DISTINCT ON (a.job_id) a.job_id, a.worker_id, a.started_at
  FROM attempts a WHERE a.deleted_at IS NULL ORDER BY a.job_id, a.started_at
),
l AS (
  SELECT extract(epoch FROM r.recovery_at - f.started_at) AS rec_s,
         extract(epoch FROM r.recovery_at
           - (SELECT max(h.occurred_at) FROM worker_heartbeats h
              WHERE h.worker_id = f.worker_id AND h.occurred_at <= r.recovery_at)) AS det_s
  FROM rec r JOIN f ON f.job_id = r.job_id
)
SELECT count(*)                                              AS recoveries,
       round(min(rec_s)::numeric, 1)                         AS rec_min,
       round(percentile_cont(0.5) WITHIN GROUP (ORDER BY rec_s)::numeric, 1) AS rec_p50,
       round(percentile_cont(0.9) WITHIN GROUP (ORDER BY rec_s)::numeric, 1) AS rec_p90,
       round(max(rec_s)::numeric, 1)                         AS rec_max,
       round(min(det_s)::numeric, 1)                         AS det_min,
       round(percentile_cont(0.5) WITHIN GROUP (ORDER BY det_s)::numeric, 1) AS det_p50,
       round(max(det_s)::numeric, 1)                         AS det_max
FROM l;

\echo ''
\echo '== 3. how much of the recovery latency is NOT the fixed thresholds? =='
\echo '   residual = recovery_latency - 120s idle - up to 15s poll. A large'
\echo '   positive residual means the job was still running and had not yet'
\echo '   aged the message, so the delay is the WORKLOAD, not the policy.'
WITH rec AS (
  SELECT e.job_id, min(e.occurred_at) AS recovery_at
  FROM event_envelopes e WHERE e.event_type = 'task.recovery_started' GROUP BY e.job_id
),
f AS (
  SELECT DISTINCT ON (a.job_id) a.job_id, a.started_at
  FROM attempts a WHERE a.deleted_at IS NULL ORDER BY a.job_id, a.started_at
)
SELECT r.job_id,
       round(extract(epoch FROM r.recovery_at - f.started_at), 1) AS recovery_latency_s,
       round(extract(epoch FROM r.recovery_at - f.started_at) - 120, 1) AS over_the_120s
FROM rec r JOIN f ON f.job_id = r.job_id
ORDER BY 3 DESC;

\echo ''
\echo '== 4. deferrals, if an arm is running =='
\echo '   the method only ever delays a recovery, so its cost is visible here:'
\echo '   how long after the baseline would have acted did recovery happen, or'
\echo '   did the worker finish on its own and make recovery unnecessary?'
SELECT d.job_id,
       d.first_deferral,
       d.deferrals,
       r.recovery_at,
       CASE WHEN r.recovery_at IS NULL THEN 'never recovered -- worker finished'
            ELSE 'recovered later' END AS outcome,
       round(extract(epoch FROM r.recovery_at - d.first_deferral), 1) AS delay_added_s
FROM (
  SELECT job_id, min(occurred_at) AS first_deferral, count(*) AS deferrals
  FROM event_envelopes WHERE event_type = 'task.recovery_deferred_by_signals'
  GROUP BY job_id
) d
LEFT JOIN (
  SELECT job_id, min(occurred_at) AS recovery_at
  FROM event_envelopes WHERE event_type = 'task.recovery_started' GROUP BY job_id
) r ON r.job_id = d.job_id
ORDER BY d.first_deferral;
