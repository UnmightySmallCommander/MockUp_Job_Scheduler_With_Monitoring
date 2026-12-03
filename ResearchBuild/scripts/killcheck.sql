-- SPECIFICITY: do the signals go dark when a worker is genuinely dead?
--
--   Get-Content scripts\killcheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- This is the mirror of the heartbeat-suppression run and it is the more
-- important half. That run showed the signals keep saying "alive" while the
-- worker IS alive. On its own that proves nothing: a signal permanently stuck
-- on "alive" would have passed it. What has to be shown is that the same
-- signals say "dead" when the worker is dead, and how quickly.
--
-- A SIGKILLed worker leaves stopped_at NULL, because MarkStopped never runs. So
-- the sampler keeps listing it as live and keeps writing samples for it, which
-- is exactly what is needed: the corpse stays under observation.
--
-- Expected, and what each result would mean:
--   S1 crosses the 5,100ms ceiling within ~5s        -> it is a real detector
--   S1 stays under the ceiling                       -> FATAL, it is measuring
--                                                       the group, not the worker
--   S2 goes to zero and stays there                  -> correct
--   S2 reports an ack after the kill                 -> the ack-ambiguity fix
--                                                       [03] is not working
--   A1 ages without bound                            -> correct
--   recovery for the dead worker's work is CORRECT   -> the baseline is right
--                                                       in the common case

\echo '== 0. the kill: last heartbeat of a worker that never shut down cleanly =='

DROP TABLE IF EXISTS kill;

CREATE TEMP TABLE kill AS
WITH last_hb AS (
  SELECT h.worker_id, max(h.occurred_at) AS last_heartbeat_at
  FROM worker_heartbeats h
  WHERE h.worker_id IN (SELECT DISTINCT worker_id FROM worker_signal_samples)
  GROUP BY h.worker_id
),
newest AS (
  SELECT DISTINCT ON (worker_id) worker_id, instance_id, started_at, stopped_at
  FROM workers
  WHERE deleted_at IS NULL
  ORDER BY worker_id, started_at DESC
)
SELECT l.worker_id,
       l.last_heartbeat_at AS killed_at,
       round(extract(epoch FROM max(s.observed_at) - l.last_heartbeat_at))::int AS observed_for_seconds,
       count(s.*) AS sweeps_after_kill
FROM last_hb l
JOIN newest n ON n.worker_id = l.worker_id AND n.stopped_at IS NULL
JOIN worker_signal_samples s ON s.worker_id = l.worker_id
                            AND s.observed_at > l.last_heartbeat_at
GROUP BY l.worker_id, l.last_heartbeat_at
HAVING count(s.*) >= 2
ORDER BY count(s.*) DESC;

\echo '   one row per worker that stopped heartbeating and was still being'
\echo '   sampled afterwards. A cleanly shut down worker has stopped_at set and'
\echo '   does not appear. Empty here means nothing was killed.'
SELECT * FROM kill;

\echo ''
\echo '== 1. TIME TO DARK, per signal, per killed worker =='
\echo '   seconds from the last heartbeat to the first sweep where each signal'
\echo '   stopped claiming life. NULL means it never went dark, which for S1'
\echo '   would be a fatal result.'
SELECT k.worker_id,
       round(extract(epoch FROM min(s.observed_at) FILTER (WHERE s.consumer_idle_ms > 5100)
             - k.killed_at), 1)                                  AS s1_dark_after_s,
       round(extract(epoch FROM min(s.observed_at) FILTER (WHERE s.acked_since_last = 0)
             - k.killed_at), 1)                                  AS s2_dark_after_s,
       round(extract(epoch FROM min(s.observed_at) FILTER (WHERE s.last_completion_age_ms > 15000)
             - k.killed_at), 1)                                  AS a1_dark_after_s,
       round(extract(epoch FROM min(s.observed_at) FILTER (
               WHERE s.consumer_idle_ms > 5100
                 AND s.acked_since_last = 0
                 AND (s.last_completion_age_ms IS NULL OR s.last_completion_age_ms > 15000))
             - k.killed_at), 1)                                  AS all_dark_after_s
FROM kill k
JOIN worker_signal_samples s ON s.worker_id = k.worker_id AND s.observed_at > k.killed_at
GROUP BY k.worker_id, k.killed_at ORDER BY k.worker_id;

\echo ''
\echo '== 2. every sweep after the kill, for the killed worker =='
\echo '   read down the columns: all three should turn f and stay f.'
SELECT s.observed_at,
       round(extract(epoch FROM s.observed_at - k.killed_at))::int AS sec_after_kill,
       s.heartbeat_age_ms,
       s.consumer_idle_ms,
       (s.consumer_idle_ms <= 5100)            AS s1_alive,
       s.acked_since_last,
       (s.acked_since_last > 0)                AS s2_alive,
       s.last_completion_age_ms,
       (s.last_completion_age_ms <= 15000)     AS a1_alive,
       s.pending_count,
       s.running_attempts,
       s.fleet_size,
       s.fleet_silent_count
FROM kill k
JOIN worker_signal_samples s ON s.worker_id = k.worker_id
WHERE s.observed_at BETWEEN k.killed_at - interval '60 seconds'
                        AND k.killed_at + interval '5 minutes'
ORDER BY k.worker_id, s.observed_at;

\echo ''
\echo '== 3. SPECIFICITY CHECK: any claim of life after the kill? =='
\echo '   a false ack here means the reclaimer acked a reclaimed message and it'
\echo '   was credited to the dead worker -- the exact bug fix [03] prevents.'
\echo '   acked_ambiguous is where those should land instead.'
SELECT k.worker_id,
       count(*)                                            AS sweeps_after,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100)   AS s1_claimed_life,
       count(*) FILTER (WHERE s.acked_since_last > 0)       AS s2_claimed_life,
       sum(s.acked_since_last)                              AS clean_acks_after_death,
       sum(s.acked_ambiguous)                               AS ambiguous_after_death,
       sum(s.reassigned_since_last)                         AS reassigned_away
FROM kill k
JOIN worker_signal_samples s ON s.worker_id = k.worker_id AND s.observed_at > k.killed_at + interval '15 seconds'
GROUP BY k.worker_id ORDER BY k.worker_id;

\echo ''
\echo '== 4. was the recovery CORRECT? =='
\echo '   every job whose first attempt belonged to a killed worker. A second'
\echo '   attempt here is a correct recovery, and the first attempt should NOT'
\echo '   have succeeded afterwards. If it did, the kill did not take.'
SELECT a.job_id, a.worker_id, a.status, a.started_at, a.finished_at,
       row_number() OVER (PARTITION BY a.job_id ORDER BY a.started_at) AS attempt_no
FROM attempts a
WHERE a.deleted_at IS NULL
  AND a.job_id IN (
    SELECT a2.job_id FROM attempts a2
    WHERE a2.deleted_at IS NULL AND a2.worker_id IN (SELECT worker_id FROM kill)
  )
ORDER BY a.job_id, a.started_at;

\echo ''
\echo '== 5. the controls over the same period =='
SELECT s.worker_id,
       count(*)                                           AS sweeps,
       max(s.heartbeat_age_ms)                            AS hb_age_max,
       count(*) FILTER (WHERE s.consumer_idle_ms <= 5100) AS s1_alive,
       count(*) FILTER (WHERE s.acked_since_last > 0)     AS s2_alive
FROM worker_signal_samples s
WHERE s.worker_id NOT IN (SELECT worker_id FROM kill)
  AND s.observed_at > (SELECT min(killed_at) FROM kill)
GROUP BY s.worker_id ORDER BY s.worker_id;
