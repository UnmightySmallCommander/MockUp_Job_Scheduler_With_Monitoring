-- Max or sum? Which signals carry it? Answered offline, from one run's data.
--
--   Get-Content scripts\scorecheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- The scorer records four per-signal confidences on every sample and decides
-- nothing. Every combination form and every leave-one-out mask is therefore a
-- function of stored columns, computable here rather than by running 2 forms x
-- 6 masks x N thresholds as separate experiments.
--
-- THE LABELLING TRICK, which is what makes this work.
--
-- Ground truth comes free from the heartbeat table. For any sample where the
-- heartbeat was already stale, ask whether that worker EVER wrote another
-- heartbeat afterwards. If it did, it was alive at that moment and deferring
-- would have been correct. If it never did, it was dead and deferring would
-- have been a mistake. No injection log or manual labelling is needed.
--
-- The one correction that matters: a worker alive at the END of the run also
-- has no later heartbeat. Samples within the last few minutes of the run are
-- therefore excluded, or every live worker would be labelled dead.

\echo '== 0. VALIDITY: is there anything to analyse? =='
\echo '   scorer_version must be the recording rule, and the components must'
\echo '   not be uniformly zero. All zero means the scorer never ran.'
SELECT scorer_version,
       count(*)                                     AS samples,
       count(*) FILTER (WHERE conf_s1 > 0)          AS s1_fired,
       count(*) FILTER (WHERE conf_s2 > 0)          AS s2_fired,
       count(*) FILTER (WHERE conf_a1 > 0)          AS a1_fired,
       count(*) FILTER (WHERE conf_a2 > 0)          AS a2_fired,
       count(*) FILTER (WHERE veto_fired)           AS veto_fired,
       round(max(score_sum)::numeric, 3)            AS max_sum_seen
FROM worker_signal_samples
GROUP BY scorer_version ORDER BY samples DESC;

\echo ''
\echo '== 1. per-signal confidence, over every sample =='
SELECT 'S1' AS signal,
       count(*) FILTER (WHERE conf_s1 >= 1)              AS full_strength,
       count(*) FILTER (WHERE conf_s1 > 0 AND conf_s1 < 1) AS decaying,
       count(*) FILTER (WHERE conf_s1 = 0)               AS silent,
       round(avg(conf_s1)::numeric, 3)                   AS mean
FROM worker_signal_samples
UNION ALL SELECT 'S2',
       count(*) FILTER (WHERE conf_s2 >= 1),
       count(*) FILTER (WHERE conf_s2 > 0 AND conf_s2 < 1),
       count(*) FILTER (WHERE conf_s2 = 0),
       round(avg(conf_s2)::numeric, 3) FROM worker_signal_samples
UNION ALL SELECT 'A1',
       count(*) FILTER (WHERE conf_a1 >= 1),
       count(*) FILTER (WHERE conf_a1 > 0 AND conf_a1 < 1),
       count(*) FILTER (WHERE conf_a1 = 0),
       round(avg(conf_a1)::numeric, 3) FROM worker_signal_samples
UNION ALL SELECT 'A2',
       count(*) FILTER (WHERE conf_a2 >= 1),
       count(*) FILTER (WHERE conf_a2 > 0 AND conf_a2 < 1),
       count(*) FILTER (WHERE conf_a2 = 0),
       round(avg(conf_a2)::numeric, 3) FROM worker_signal_samples;

\echo ''
\echo '== 2. the labelled set: stale-heartbeat samples, alive vs dead =='
\echo '   these are the only samples a recovery decision could ever be taken'
\echo '   on, because GATE 2 vetoes everything else before the score is read.'

DROP TABLE IF EXISTS labelled;

CREATE TEMP TABLE labelled AS
WITH run_end AS (
  SELECT max(occurred_at) AS last_beat FROM worker_heartbeats
)
SELECT s.worker_id,
       s.observed_at,
       s.heartbeat_age_ms,
       s.conf_s1, s.conf_s2, s.conf_a1, s.conf_a2,
       s.score_max, s.score_sum, s.veto_fired,
       s.running_attempts, s.capacity, s.fleet_size, s.fleet_silent_count,
       EXISTS (
         SELECT 1 FROM worker_heartbeats h
         WHERE h.worker_id = s.worker_id
           AND h.occurred_at > s.observed_at
       ) AS was_alive
FROM worker_signal_samples s, run_end r
WHERE s.heartbeat_age_ms IS NOT NULL
  AND s.heartbeat_age_ms > 30000
  -- a worker still alive when the run ended also has no later heartbeat
  AND s.observed_at < r.last_beat - interval '3 minutes';

SELECT was_alive,
       count(*)                                  AS samples,
       count(DISTINCT worker_id)                 AS workers,
       round(avg(score_max)::numeric, 3)         AS mean_max,
       round(avg(score_sum)::numeric, 3)         AS mean_sum
FROM labelled GROUP BY was_alive ORDER BY was_alive DESC;

\echo ''
\echo '   was_alive = true  -> deferring would have been CORRECT'
\echo '   was_alive = false -> deferring would have STRANDED a dead worker'
\echo '   Empty means no sample ever had a stale heartbeat: nothing to decide,'
\echo '   so run an injection or a termination before reading further.'

\echo ''
\echo '== 3. THE ANSWER: every combination at every threshold =='
\echo '   correct_defer  = alive, and the rule would hold off          (good)'
\echo '   missed         = alive, and the rule would recover anyway    (a duplicate)'
\echo '   wrong_defer    = dead,  and the rule would hold off          (delayed recovery)'
\echo '   correct_act    = dead,  and the rule would recover           (good)'
WITH thresholds AS (
  SELECT unnest(ARRAY[0.1, 0.3, 0.5, 0.7, 1.0, 1.5, 2.0]) AS t
),
forms AS (
  SELECT l.*, f.form,
         CASE f.form
           WHEN 'max' THEN l.score_max
           ELSE            l.score_sum
         END AS score
  FROM labelled l
  CROSS JOIN (VALUES ('max'), ('sum')) AS f(form)
)
SELECT f.form, t.t AS threshold,
       count(*) FILTER (WHERE f.was_alive     AND f.score >= t.t) AS correct_defer,
       count(*) FILTER (WHERE f.was_alive     AND f.score <  t.t) AS missed,
       count(*) FILTER (WHERE NOT f.was_alive AND f.score >= t.t) AS wrong_defer,
       count(*) FILTER (WHERE NOT f.was_alive AND f.score <  t.t) AS correct_act
FROM forms f CROSS JOIN thresholds t
GROUP BY f.form, t.t
ORDER BY f.form, t.t;

\echo ''
\echo '   A threshold is usable where missed and wrong_defer are both small.'
\echo '   With max, thresholds above 1.0 can never fire. With sum they can,'
\echo '   which is the difference the two forms are being compared on.'

\echo ''
\echo '== 4. LEAVE-ONE-OUT: what does each signal contribute? =='
\echo '   each row drops one signal and recomputes both forms. A signal whose'
\echo '   removal changes nothing is carrying nothing on this data.'
WITH v AS (
  SELECT *,
         GREATEST(conf_s2, conf_a1, conf_a2)              AS max_no_s1,
         GREATEST(conf_s1, conf_a1, conf_a2)              AS max_no_s2,
         GREATEST(conf_s1, conf_s2, conf_a2)              AS max_no_a1,
         GREATEST(conf_s1, conf_s2, conf_a1)              AS max_no_a2,
         conf_s2 + conf_a1 + conf_a2                      AS sum_no_s1,
         conf_s1 + conf_a1 + conf_a2                      AS sum_no_s2,
         conf_s1 + conf_s2 + conf_a2                      AS sum_no_a1,
         conf_s1 + conf_s2 + conf_a1                      AS sum_no_a2
  FROM labelled
)
SELECT 'full'  AS arm,
       count(*) FILTER (WHERE was_alive AND score_max > 0) AS alive_covered_max,
       count(*) FILTER (WHERE was_alive AND score_max = 0) AS alive_dark_max,
       round(avg(score_sum)      FILTER (WHERE was_alive)::numeric, 3) AS alive_mean_sum,
       round(avg(score_sum)      FILTER (WHERE NOT was_alive)::numeric, 3) AS dead_mean_sum
FROM v
UNION ALL SELECT 'no-S1',
       count(*) FILTER (WHERE was_alive AND max_no_s1 > 0),
       count(*) FILTER (WHERE was_alive AND max_no_s1 = 0),
       round(avg(sum_no_s1) FILTER (WHERE was_alive)::numeric, 3),
       round(avg(sum_no_s1) FILTER (WHERE NOT was_alive)::numeric, 3) FROM v
UNION ALL SELECT 'no-S2',
       count(*) FILTER (WHERE was_alive AND max_no_s2 > 0),
       count(*) FILTER (WHERE was_alive AND max_no_s2 = 0),
       round(avg(sum_no_s2) FILTER (WHERE was_alive)::numeric, 3),
       round(avg(sum_no_s2) FILTER (WHERE NOT was_alive)::numeric, 3) FROM v
UNION ALL SELECT 'no-A1',
       count(*) FILTER (WHERE was_alive AND max_no_a1 > 0),
       count(*) FILTER (WHERE was_alive AND max_no_a1 = 0),
       round(avg(sum_no_a1) FILTER (WHERE was_alive)::numeric, 3),
       round(avg(sum_no_a1) FILTER (WHERE NOT was_alive)::numeric, 3) FROM v
UNION ALL SELECT 'no-A2',
       count(*) FILTER (WHERE was_alive AND max_no_a2 > 0),
       count(*) FILTER (WHERE was_alive AND max_no_a2 = 0),
       round(avg(sum_no_a2) FILTER (WHERE was_alive)::numeric, 3),
       round(avg(sum_no_a2) FILTER (WHERE NOT was_alive)::numeric, 3) FROM v;

\echo ''
\echo '   alive_dark_max is the number that matters: live workers no signal'
\echo '   could see. It is zero for the full set in every run so far, and any'
\echo '   arm where it rises is the arm whose signal was doing the work.'

\echo ''
\echo '== 5. the all-dark rows, which should only ever be dead workers =='
SELECT was_alive, count(*) AS samples, count(DISTINCT worker_id) AS workers,
       min(observed_at) AS first, max(observed_at) AS last
FROM labelled
WHERE conf_s1 = 0 AND conf_s2 = 0 AND conf_a1 = 0 AND conf_a2 = 0
GROUP BY was_alive ORDER BY was_alive DESC;

\echo ''
\echo '   was_alive = true here is the failure case for the whole method: a'
\echo '   worker that was alive and that no signal could see. Investigate any'
\echo '   such row individually before trusting a threshold.'

\echo ''
\echo '== 6. did the veto fire, and was it right? =='
SELECT veto_fired, was_alive, count(*) AS samples,
       round(avg(fleet_silent_count::numeric / NULLIF(fleet_size, 0)), 2) AS mean_silent_ratio
FROM labelled GROUP BY veto_fired, was_alive ORDER BY veto_fired DESC, was_alive DESC;
