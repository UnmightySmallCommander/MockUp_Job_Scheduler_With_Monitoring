-- Does recording pending IDs rescue S2 at saturation?
--
--   Get-Content scripts\s2check.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- The claim being tested: the pending COUNT goes flat when a worker is at
-- capacity, because every completion is instantly replaced by a new claim, but
-- MEMBERSHIP still turns over. If that holds, Q2 below will show a large number
-- of sweeps where the count did not move and an acknowledgement happened anyway.

\echo '== 1. coverage, and how much of the run was actually saturated =='
SELECT count(*) AS samples,
       count(DISTINCT worker_id) AS workers,
       round(extract(epoch FROM max(observed_at) - min(observed_at))/60.0, 1) AS minutes,
       count(*) FILTER (WHERE pending_count >= capacity) AS at_capacity,
       count(*) FILTER (WHERE diff_valid)                AS diffable
FROM worker_signal_samples;

\echo ''
\echo '== 2. THE TEST: count flat, but something was still acknowledged =='
\echo '   rescued = sweeps the old count-only signal would have called silent'
\echo '   and the id-based signal correctly calls alive.'
WITH seq AS (
  SELECT worker_id, observed_at, pending_count, capacity,
         acked_since_last, reassigned_since_last, diff_valid,
         lag(pending_count) OVER (PARTITION BY worker_id ORDER BY observed_at) AS prev_count
  FROM worker_signal_samples
  WHERE consumer_seen
)
SELECT worker_id,
       count(*) FILTER (WHERE prev_count IS NOT NULL AND pending_count = prev_count) AS count_flat,
       count(*) FILTER (WHERE prev_count IS NOT NULL AND pending_count = prev_count
                              AND diff_valid AND acked_since_last > 0)               AS rescued,
       count(*) FILTER (WHERE prev_count IS NOT NULL AND pending_count < prev_count) AS count_dropped
FROM seq
GROUP BY worker_id ORDER BY worker_id;

\echo ''
\echo '== 3. the same thing restricted to sweeps where the worker was FULL =='
\echo '   this is where the count-only signal failed hardest last time.'
WITH seq AS (
  SELECT worker_id, pending_count, capacity, acked_since_last, diff_valid,
         lag(pending_count) OVER (PARTITION BY worker_id ORDER BY observed_at) AS prev_count
  FROM worker_signal_samples WHERE consumer_seen
)
SELECT count(*)                                                      AS full_and_flat,
       count(*) FILTER (WHERE acked_since_last > 0)                  AS with_an_ack,
       round(100.0*count(*) FILTER (WHERE acked_since_last > 0)
             / NULLIF(count(*),0), 1)                                AS pct_rescued
FROM seq
WHERE diff_valid AND pending_count >= capacity AND pending_count = prev_count;

\echo ''
\echo '== 4. XAutoClaim reassignments: the theory about the misclassified samples =='
\echo '   non-zero confirms the reclaimer is taking messages from LIVE workers'
\echo '   whose jobs ran past the 120s idle threshold.'
SELECT worker_id,
       count(*) FILTER (WHERE reassigned_since_last > 0) AS sweeps_with_reassignment,
       sum(reassigned_since_last)                        AS messages_reassigned,
       sum(acked_since_last)                             AS messages_acked,
       sum(acked_ambiguous)                              AS acked_ambiguous,
       sum(still_held_since_last)                        AS messages_still_held
FROM worker_signal_samples
WHERE diff_valid GROUP BY worker_id ORDER BY worker_id;

\echo ''
\echo '== 5. does reassignment explain the slot-free samples above the ceiling? =='
\echo '   if the high-idle slot-free rows cluster where reassignment happened,'
\echo '   the explanation from the previous run holds.'
SELECT CASE WHEN pending_count >= capacity THEN 'full'
            WHEN pending_count > 0 THEN 'busy, slot free'
            ELSE 'idle' END                                   AS state,
       count(*)                                               AS n,
       count(*) FILTER (WHERE consumer_idle_ms > 5100)         AS over_ceiling,
       count(*) FILTER (WHERE reassigned_since_last > 0)       AS with_reassignment,
       count(*) FILTER (WHERE consumer_idle_ms > 5100
                              AND reassigned_since_last > 0)   AS both
FROM worker_signal_samples
WHERE consumer_seen AND diff_valid
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 6. sanity: ids are actually being recorded =='
SELECT count(*) AS with_ids,
       round(avg(length(pending_entries) - length(replace(pending_entries, ',', '')) + 1), 2) AS avg_ids_per_sample
FROM worker_signal_samples
WHERE pending_entries <> '';

\echo ''
\echo '== 7. how often is an acknowledgement ambiguous? =='
\echo '   ambiguous = the id left the group, but it was old enough that the'
\echo '   reclaimer could have taken and acked it instead of the worker.'
\echo '   Those are NOT counted as proof of life. High numbers here mean the'
\echo '   evidence is thinner than the clean ack count suggests.'
SELECT sum(acked_since_last)  AS clean_acks,
       sum(acked_ambiguous)   AS ambiguous,
       round(100.0*sum(acked_ambiguous)
             / NULLIF(sum(acked_since_last) + sum(acked_ambiguous), 0), 1) AS pct_ambiguous
FROM worker_signal_samples WHERE diff_valid;

\echo ''
\echo '== 8. INDEPENDENCE: do the three signals actually cover each other? =='
\echo '   all_dark = no signal had any evidence of life for that worker on'
\echo '   that sweep. A healthy worker landing here is indistinguishable from'
\echo '   a dead one on the evidence available.'
\echo '   Overnight baseline, with the OLD count-only S2: 0.3% with a free'
\echo '   slot, 16.8% at capacity, because the count form never once fired'
\echo '   for a full worker (0 of 939). This is the number the id-based form'
\echo '   was supposed to fix.'
SELECT CASE WHEN pending_count >= capacity THEN 'full' ELSE 'has slot' END AS state,
       count(*)                                                 AS n,
       count(*) FILTER (WHERE consumer_idle_ms <= 5100)          AS s1_alive,
       count(*) FILTER (WHERE acked_since_last > 0)              AS s2_alive,
       count(*) FILTER (WHERE last_completion_age_ms <= 15000)   AS a1_alive,
       count(*) FILTER (WHERE consumer_idle_ms > 5100
                        AND acked_since_last = 0
                        AND (last_completion_age_ms IS NULL
                             OR last_completion_age_ms > 15000)) AS all_dark,
       round(100.0 * count(*) FILTER (WHERE consumer_idle_ms > 5100
                        AND acked_since_last = 0
                        AND (last_completion_age_ms IS NULL
                             OR last_completion_age_ms > 15000)) / NULLIF(count(*),0), 2) AS pct_dark
FROM worker_signal_samples
WHERE consumer_seen AND diff_valid
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 9. the worst case: full AND no Postgres-sourced evidence =='
\echo '   A1 is read from Postgres, so it goes silent in a database partition.'
\echo '   At capacity A1 was carrying 75% of the coverage, so full + partition'
\echo '   leaves the Redis-sourced S2 as the only signal standing. This counts'
\echo '   how often that combination occurred.'
SELECT count(*) AS full_and_no_a1,
       count(*) FILTER (WHERE acked_since_last > 0)     AS saved_by_s2,
       count(*) FILTER (WHERE consumer_idle_ms <= 5100) AS saved_by_s1,
       count(*) FILTER (WHERE acked_since_last = 0
                        AND consumer_idle_ms > 5100)    AS nothing_left
FROM worker_signal_samples
WHERE consumer_seen AND diff_valid
  AND pending_count >= capacity
  AND (last_completion_age_ms IS NULL OR last_completion_age_ms > 15000);
