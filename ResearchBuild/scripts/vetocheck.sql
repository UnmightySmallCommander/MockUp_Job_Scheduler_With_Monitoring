-- CAN THE VETO TELL "TWO WORKERS DIED" FROM "THE DATABASE DIED"?
--
--   Get-Content scripts\vetocheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- WHY THIS EXPERIMENT WAS MISSING, AND WHY IT IS A THREAT
--
-- The correlated-silence veto works on one number: how many of the fleet are
-- silent at once. Its premise is that one worker going quiet is that worker's
-- problem, while everyone going quiet is a shared dependency.
--
-- On a fleet of three, "two of three died" and "the database died" are 0.67 and
-- 1.00 on that scale. Those are not far apart, and the first is a case where
-- recovery is CORRECT and must not be suppressed. If the veto cannot separate
-- them, it either blocks correct recoveries or fails to block the stampede, and
-- there is no threshold that does both.
--
-- This is the experiment that could force the veto to be dropped or redesigned,
-- which is exactly why it has to be run rather than reasoned about.
--
-- HOW TO RUN -- three runs, wiped between, saved separately:
--   A) kill 1 of 3   ->  expect ratio 0.33, recovery correct, veto must NOT fire
--   B) kill 2 of 3   ->  expect ratio 0.67, recovery correct, veto must NOT fire
--   C) pause Postgres ->  expect ratio 1.00, recovery WRONG,  veto MUST fire
--
-- Then compare the three saved outputs of Q1. The question the paper answers is
-- whether a single threshold sits cleanly between B and C. If it does not, say
-- so: a veto with no valid threshold is a finding, not a failure.

\echo '== 1. THE DISTRIBUTION: silent ratio over every sweep in this run =='
\echo '   run this once per condition and compare the saved outputs. What'
\echo '   matters is whether the ratios from B and C overlap.'
SELECT s.fleet_size,
       s.fleet_silent_count,
       round(s.fleet_silent_count::numeric / NULLIF(s.fleet_size, 0), 2) AS silent_ratio,
       count(*)                                     AS sweeps,
       min(s.observed_at)                           AS first_seen,
       max(s.observed_at)                           AS last_seen,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100) AS s1_alive_sweeps,
       count(*) FILTER (WHERE s.acked_since_last > 0)     AS s2_alive_sweeps
FROM worker_signal_samples s
GROUP BY s.fleet_size, s.fleet_silent_count
ORDER BY silent_ratio, s.fleet_size;

\echo ''
\echo '== 2. the discriminator the ratio alone does not have =='
\echo '   a dead worker is silent on the heartbeat AND dark on Redis. A worker'
\echo '   cut off by a database failure is silent on the heartbeat and ALIVE on'
\echo '   Redis. So the useful quantity is not how many are silent, it is how'
\echo '   many are silent WHILE STILL VISIBLE IN REDIS.'
\echo '   This is the number the veto should probably be built on instead.'
SELECT s.observed_at,
       s.fleet_size,
       s.fleet_silent_count                                     AS silent,
       count(*) FILTER (WHERE s.heartbeat_age_ms > 30000
                          AND s.consumer_idle_ms <= 5100)        AS silent_but_redis_alive,
       count(*) FILTER (WHERE s.heartbeat_age_ms > 30000
                          AND (NOT s.consumer_seen OR s.consumer_idle_ms > 5100)) AS silent_and_redis_dark
FROM worker_signal_samples s
GROUP BY s.observed_at, s.fleet_size, s.fleet_silent_count
HAVING s.fleet_silent_count > 0
ORDER BY s.observed_at;

\echo ''
\echo '== 3. per worker, for the sweeps where anyone was silent =='
SELECT s.observed_at, s.worker_id,
       s.heartbeat_age_ms,
       (s.heartbeat_age_ms > 30000)      AS silent,
       s.consumer_seen,
       s.consumer_idle_ms,
       (s.consumer_idle_ms <= 5100)      AS s1_alive,
       s.running_attempts,
       s.fleet_silent_count, s.fleet_size
FROM worker_signal_samples s
WHERE s.fleet_silent_count > 0
ORDER BY s.observed_at, s.worker_id;

\echo ''
\echo '== 4. sanity: is the fleet big enough for any of this to mean anything? =='
\echo '   fleet_size below 3 makes every ratio above degenerate. Note that a'
\echo '   SIGKILLed worker keeps counting toward fleet_size for ever, because'
\echo '   stopped_at is never set -- so after a kill the denominator is correct'
\echo '   but it includes a corpse, which is intended.'
SELECT fleet_size, count(DISTINCT observed_at) AS sweeps,
       min(observed_at) AS from_, max(observed_at) AS to_
FROM worker_signal_samples
GROUP BY fleet_size ORDER BY fleet_size;

\echo ''
\echo '== 5. recoveries in this run, for pairing with the ratio above =='
SELECT event_type, count(*) AS n, min(occurred_at) AS first, max(occurred_at) AS last
FROM event_envelopes
WHERE event_type IN ('task.recovery_started', 'task.recovery_deferred_by_signals')
GROUP BY event_type ORDER BY event_type;
