-- Gate check: do the candidate signals vary at all under load?
--
--   docker exec -i pii-test-postgres psql -U postgres -d mydb_two -f - < scripts/gatecheck.sql
--
-- A signal that is flat here is dropped and reported as dropped. That is a
-- result, not a setback: it is §5.2 doing its job.

\echo '== 1. sample coverage: how much data, over what window, how many workers =='
SELECT count(*)              AS samples,
       count(DISTINCT worker_id) AS workers,
       min(observed_at)      AS first_sample,
       max(observed_at)      AS last_sample,
       round(extract(epoch FROM max(observed_at) - min(observed_at)) / 60.0, 1) AS minutes
FROM worker_signal_samples;

\echo ''
\echo '== 2. DOES IT VARY: spread of every signal, per worker =='
\echo '   sd at or near zero means the signal is flat and the candidate is dead.'
SELECT worker_id,
       count(*) AS n,
       round(avg(heartbeat_age_ms))::int       AS hb_avg,
       round(stddev(heartbeat_age_ms))::int    AS hb_sd,
       max(heartbeat_age_ms)                   AS hb_max,
       round(avg(consumer_idle_ms))::int       AS idle_avg,
       round(stddev(consumer_idle_ms))::int    AS idle_sd,
       max(consumer_idle_ms)                   AS idle_max,
       round(avg(pending_count), 2)            AS pend_avg,
       max(pending_count)                      AS pend_max,
       max(pending_oldest_idle_ms)             AS pend_oldest_max,
       round(avg(running_attempts), 2)         AS running_avg,
       max(running_attempts)                   AS running_max,
       max(unfinished_attempts)                AS unfinished_max
FROM worker_signal_samples
GROUP BY worker_id ORDER BY worker_id;

\echo ''
\echo '== 3. MAX_CONCURRENCY actually took effect? =='
\echo '   running_max stuck at 1 means the claim loop is still serialising.'
SELECT max(running_attempts) AS running_max,
       max(capacity)         AS capacity_reported,
       max(unfinished_attempts) AS unfinished_max
FROM worker_signal_samples;

\echo ''
\echo '== 4. consumer idle while BUSY vs while IDLE =='
\echo '   the whole question for S1: does a busy worker stay below the poll ceiling?'
SELECT CASE WHEN unfinished_attempts > 0 THEN 'busy' ELSE 'idle' END AS state,
       count(*) AS n,
       round(avg(consumer_idle_ms))::int    AS idle_avg,
       round(stddev(consumer_idle_ms))::int AS idle_sd,
       min(consumer_idle_ms)                AS idle_min,
       max(consumer_idle_ms)                AS idle_max
FROM worker_signal_samples
WHERE consumer_seen
GROUP BY 1;

\echo ''
\echo '== 5. does the pending count ever DROP between sweeps? =='
\echo '   a drop is an ack, which is proof of life through Redis rather than a level.'
WITH seq AS (
  SELECT worker_id, observed_at, pending_count,
         lag(pending_count) OVER (PARTITION BY worker_id ORDER BY observed_at) AS prev
  FROM worker_signal_samples WHERE consumer_seen
)
SELECT worker_id,
       count(*) FILTER (WHERE pending_count < prev) AS drops,
       count(*) FILTER (WHERE pending_count > prev) AS rises,
       count(*) FILTER (WHERE pending_count = prev) AS flat
FROM seq WHERE prev IS NOT NULL
GROUP BY worker_id ORDER BY worker_id;

\echo ''
\echo '== 6. time since last completion: distribution while the worker HAS work =='
\echo '   used asymmetrically, so only the low end is evidence. Is there a low end?'
SELECT count(*) AS n,
       percentile_disc(0.50) WITHIN GROUP (ORDER BY last_completion_age_ms) AS p50,
       percentile_disc(0.90) WITHIN GROUP (ORDER BY last_completion_age_ms) AS p90,
       percentile_disc(0.99) WITHIN GROUP (ORDER BY last_completion_age_ms) AS p99,
       max(last_completion_age_ms) AS max
FROM worker_signal_samples
WHERE last_completion_age_ms IS NOT NULL AND unfinished_attempts > 0;

\echo ''
\echo '== 7. heartbeat write failures: the thing that sets the floor =='
\echo '   a gap near 20000 or 30000 is one or two writes that never landed.'
\echo '   zero rows here means writes never failed, and the 30s window is three'
\echo '   times a margin for something that does not happen.'
SELECT worker_id, observed_at, heartbeat_age_ms
FROM worker_signal_samples
WHERE heartbeat_age_ms > 15000
ORDER BY heartbeat_age_ms DESC LIMIT 20;

\echo ''
\echo '== 8. fleet view: how often were several workers silent at once? =='
\echo '   this is what the correlated-silence veto would have fired on.'
SELECT fleet_size,
       fleet_silent_count,
       count(DISTINCT sweep_id) AS sweeps
FROM worker_signal_samples
GROUP BY 1, 2 ORDER BY 1, 2;

\echo ''
\echo '== 9. declared vs observed: running_attempts is from the heartbeat and is stale =='
\echo '   disagreement here is clock skew, not fault. If it is common, the'
\echo '   says-versus-does candidate is unusable in its naive form.'
SELECT count(*) FILTER (WHERE running_attempts = unfinished_attempts) AS agree,
       count(*) FILTER (WHERE running_attempts <> unfinished_attempts) AS disagree,
       round(100.0 * count(*) FILTER (WHERE running_attempts <> unfinished_attempts) / count(*), 1) AS pct_disagree
FROM worker_signal_samples;
