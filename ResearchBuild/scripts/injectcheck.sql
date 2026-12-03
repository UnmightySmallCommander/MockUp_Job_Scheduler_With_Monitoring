-- Did the signals discriminate during the injected heartbeat failure?
--
--   Get-Content scripts\injectcheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- The injected worker was ALIVE throughout: executing, polling Redis,
-- acknowledging messages. Only its heartbeat writes were suppressed. So the
-- question is simple to state and the whole paper rests on it:
--
--   while the heartbeat said nothing, did the Redis-sourced signals keep
--   saying the worker was alive?
--
-- 2026-11-05, SECOND VERSION. The first version found the injection by taking
-- the LARGEST heartbeat gap in the table, which picked the multi-hour shutdown
-- between runs instead, on a component that has no signal samples at all. It
-- then produced zero rows and said nothing about why. Three changes:
--
--   1. the window is resolved ONCE into a temp table, not re-derived in every
--      query, so every section is guaranteed to be talking about the same
--      window;
--   2. it is printed first, so a wrong pick is visible immediately instead of
--      surfacing as empty results further down;
--   3. only gaps that could plausibly be an injection are considered — see the
--      three conditions below.

\echo '== 0. resolve the injection window =='

DROP TABLE IF EXISTS inj;

CREATE TEMP TABLE inj AS
WITH g AS (
  SELECT h.worker_id,
         h.occurred_at                                                   AS gap_end,
         lag(h.occurred_at) OVER (PARTITION BY h.worker_id
                                  ORDER BY h.occurred_at)                AS gap_start
  FROM worker_heartbeats h
  -- only components that are actually sampled. r1 and Schedule_Buddy emit
  -- heartbeats but are not workers, so a gap of theirs can never be the one.
  WHERE h.worker_id IN (SELECT DISTINCT worker_id FROM worker_signal_samples)
),
cand AS (
  SELECT worker_id, gap_start, gap_end, gap_end - gap_start AS gap
  FROM g
  WHERE gap_start IS NOT NULL
    -- an injection is minutes, not hours. A gap outside this range is a
    -- shutdown between runs or a process restart.
    AND gap_end - gap_start BETWEEN interval '30 seconds' AND interval '10 minutes'
)
SELECT c.worker_id,
       c.gap_start,
       c.gap_end,
       round(extract(epoch FROM c.gap)::numeric, 1) AS gap_seconds
FROM cand c
-- the discriminator between an injection and a restart: during an injection
-- the worker keeps being observed, so sweeps land INSIDE the gap. A process
-- that was down has none.
WHERE (SELECT count(*) FROM worker_signal_samples s
       WHERE s.worker_id = c.worker_id
         AND s.observed_at > c.gap_start
         AND s.observed_at < c.gap_end) >= 2
ORDER BY c.gap_end DESC
LIMIT 1;

\echo '   this is the window every section below uses. Check it against the'
\echo '   INJECTION START / END lines in the worker terminal before reading on.'
\echo '   Empty here means no gap matched, and everything below will be empty too.'
SELECT * FROM inj;

\echo ''
\echo '== 1. every candidate gap, and why the one above was chosen =='
\echo '   chosen = within 30s..10min AND sampled throughout AND most recent.'
WITH g AS (
  SELECT h.worker_id, h.occurred_at AS gap_end,
         lag(h.occurred_at) OVER (PARTITION BY h.worker_id ORDER BY h.occurred_at) AS gap_start
  FROM worker_heartbeats h
  WHERE h.worker_id IN (SELECT DISTINCT worker_id FROM worker_signal_samples)
)
SELECT g.worker_id,
       g.gap_start, g.gap_end,
       round(extract(epoch FROM g.gap_end - g.gap_start)::numeric, 1) AS gap_seconds,
       (SELECT count(*) FROM worker_signal_samples s
        WHERE s.worker_id = g.worker_id
          AND s.observed_at > g.gap_start AND s.observed_at < g.gap_end) AS sweeps_inside,
       EXISTS (SELECT 1 FROM inj
               WHERE inj.worker_id = g.worker_id AND inj.gap_end = g.gap_end) AS chosen
FROM g
WHERE g.gap_start IS NOT NULL
  AND g.gap_end - g.gap_start > interval '20 seconds'
ORDER BY g.gap_end DESC;

\echo ''
\echo '== 2. THE TEST: every sweep across the window, injected worker =='
\echo '   heartbeat_age climbing past 30000 is the fixed rule going blind.'
\echo '   s1 / s2 / a1 staying true is the other channels still reporting life.'
SELECT s.observed_at,
       CASE WHEN s.observed_at < i.gap_start THEN 'before'
            WHEN s.observed_at > i.gap_end   THEN 'after'
            ELSE 'DURING' END                     AS phase,
       s.heartbeat_age_ms,
       s.consumer_idle_ms,
       (s.consumer_idle_ms <= 5100)               AS s1_alive,
       s.acked_since_last,
       (s.acked_since_last > 0)                   AS s2_alive,
       s.last_completion_age_ms,
       (s.last_completion_age_ms <= 15000)        AS a1_alive,
       s.pending_count,
       s.running_attempts,
       s.fleet_silent_count
FROM worker_signal_samples s, inj i
WHERE s.worker_id = i.worker_id
  AND s.observed_at BETWEEN i.gap_start - interval '60 seconds'
                        AND i.gap_end   + interval '60 seconds'
ORDER BY s.observed_at;

\echo ''
\echo '== 3. summarised: before / during / after, injected worker =='
\echo '   restricted to +/-5min around the window so before and after are'
\echo '   comparable to during, and earlier runs still in the table do not leak in.'
SELECT CASE WHEN s.observed_at < i.gap_start THEN '1 before'
            WHEN s.observed_at > i.gap_end   THEN '3 after'
            ELSE '2 DURING' END                                   AS phase,
       count(*)                                                   AS sweeps,
       round(avg(s.heartbeat_age_ms))::int                        AS hb_age_avg,
       max(s.heartbeat_age_ms)                                    AS hb_age_max,
       count(*) FILTER (WHERE s.heartbeat_age_ms > 30000)         AS hb_past_30s,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100)         AS s1_alive,
       count(*) FILTER (WHERE s.acked_since_last > 0)             AS s2_alive,
       count(*) FILTER (WHERE s.last_completion_age_ms <= 15000)  AS a1_alive,
       count(*) FILTER (WHERE s.consumer_idle_ms > 5100
                        AND s.acked_since_last = 0
                        AND (s.last_completion_age_ms IS NULL
                             OR s.last_completion_age_ms > 15000)) AS all_dark
FROM worker_signal_samples s, inj i
WHERE s.worker_id = i.worker_id
  AND s.observed_at BETWEEN i.gap_start - interval '5 minutes'
                        AND i.gap_end   + interval '5 minutes'
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 4. the controls: the other workers over the same window =='
\echo '   these should look unremarkable. If they do not, something other than'
\echo '   the injection moved.'
SELECT s.worker_id,
       count(*)                                           AS sweeps,
       max(s.heartbeat_age_ms)                            AS hb_age_max,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100) AS s1_alive,
       count(*) FILTER (WHERE s.acked_since_last > 0)     AS s2_alive,
       max(s.fleet_silent_count)                          AS fleet_silent_max
FROM worker_signal_samples s, inj i
WHERE s.worker_id <> i.worker_id
  AND s.observed_at BETWEEN i.gap_start AND i.gap_end
GROUP BY s.worker_id ORDER BY s.worker_id;

\echo ''
\echo '== 5. did the reclaimer act during the window? =='
\echo '   recovery_started here means the fixed 30s rule declared a live worker'
\echo '   dead. That is the incorrect recovery the method exists to prevent.'
\echo '   ZERO is the expected result for a short injection and is NOT a failure:'
\echo '   GATE 1 is XAutoClaim MinIdle=120s on MESSAGE age, so a message of this'
\echo '   worker must sit unacked for 120s before the stale heartbeat is ever'
\echo '   consulted. Jobs shorter than that never reach the gate.'
SELECT e.event_type, e.occurred_at, e.job_id
FROM event_envelopes e, inj i
WHERE e.event_type IN ('task.recovery_started', 'attempt.duplicate_detected')
  AND e.occurred_at BETWEEN i.gap_start - interval '5 minutes'
                        AND i.gap_end   + interval '5 minutes'
ORDER BY e.occurred_at;

\echo ''
\echo '== 5b. and across the whole table, for context =='
SELECT event_type, count(*) AS n, min(occurred_at) AS first, max(occurred_at) AS last
FROM event_envelopes
WHERE event_type IN ('task.recovery_started', 'attempt.duplicate_detected')
GROUP BY event_type ORDER BY event_type;

\echo ''
\echo '== 6. abandoned attempts, and who they belonged to =='
SELECT worker_id, count(*) AS abandoned, min(finished_at) AS first, max(finished_at) AS last
FROM attempts WHERE status = 'Abandoned'
GROUP BY worker_id ORDER BY worker_id;
