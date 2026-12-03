-- COMPARING THE ARMS: the experiment the study has not yet been able to run.
--
--   Get-Content scripts\armcheck.sql -Raw | docker exec -i pii-test-postgres psql -U postgres -d mydb_two
--
-- WHY THIS EXPERIMENT WAS MISSING FROM THE LIST
--
-- Everything measured so far is about the SIGNALS -- whether they vary, whether
-- they discriminate, whether they can be trusted. Nothing compares the METHOD
-- against the BASELINE, because until internal/worker/arms.go there was no way
-- to switch between them. This is the experiment the paper's result section is
-- actually made of, and it was not on the open list at all.
--
-- ONE ARM PER RUN. There is no arm column on the sample table on purpose: an
-- arm changes the system's behaviour, so mixing two arms in one database would
-- produce an average of two different systems. Wipe between runs and save each
-- output separately, then compare the saved files.
--
--   wipe -> set RECOVERY_ARM -> run identical load -> run this -> save -> repeat
--
-- Use the SAME loadgen seed for every arm. Different arms must differ only in
-- the recovery decision, never in the workload.
--
--   RECOVERY_ARM=baseline   control: the unmodified 30s rule
--   RECOVERY_ARM=method     every signal available
--   RECOVERY_ARM=no-s1      leave-one-out, isolates S1's contribution
--   RECOVERY_ARM=no-s2      ...
--   RECOVERY_ARM=no-a1      ...
--   RECOVERY_ARM=no-veto    ...
--
-- CRITICAL SETUP REQUIREMENT. The reclaimer and the signal sweep must be in the
-- SAME process (ROLE=reclaimer,monitor), because the scorer reads
-- SignalHistory from memory. Split across processes, every arm silently
-- behaves like the baseline and produces a run that looks finished and means
-- nothing. Q0 below is the check for that.

\echo '== 0. VALIDITY GATE -- read this before anything else =='
\echo '   scorer must not be "noop" for a non-baseline arm. A score of 0 on'
\echo '   every sample means either the rule is unwritten or the arm never saw'
\echo '   any history. Either way the run below is not an arm run.'
SELECT scorer_version,
       count(*)                                  AS samples,
       count(*) FILTER (WHERE score <> 0)        AS samples_with_a_score,
       round(min(score)::numeric, 3)             AS score_min,
       round(avg(score)::numeric, 3)             AS score_avg,
       round(max(score)::numeric, 3)             AS score_max
FROM worker_signal_samples
GROUP BY scorer_version ORDER BY samples DESC;

\echo ''
\echo '   and the arm must actually have intervened at least once, OR nothing'
\echo '   recovery-worthy happened in the run. Zero of both means the run had'
\echo '   no event to test and should be rerun with an injection.'
SELECT count(*) FILTER (WHERE event_type = 'task.recovery_started')              AS recoveries,
       count(*) FILTER (WHERE event_type = 'task.recovery_deferred_by_signals')  AS deferrals
FROM event_envelopes;

\echo ''
\echo '== 1. THE HEADLINE NUMBERS for this arm =='
\echo '   incorrect_recoveries is the metric. In this system an incorrect'
\echo '   recovery and a duplicate execution are the same event (worklog entry'
\echo '   45), so a job with two attempts where the first one still finished is'
\echo '   work performed twice.'
\echo '   Counted from attempts and events, never from attempts.status, which'
\echo '   the still-running attempt overwrites (worklog [06] finding 1).'
WITH per_job AS (
  SELECT a.job_id,
         count(*)                                      AS attempts,
         count(*) FILTER (WHERE a.status = 'Succeeded') AS succeeded,
         count(*) FILTER (WHERE a.status = 'Failed')    AS failed
  FROM attempts a WHERE a.deleted_at IS NULL
  GROUP BY a.job_id
)
SELECT (SELECT count(*) FROM tasks WHERE deleted_at IS NULL)                     AS tasks_submitted,
       count(*)                                                                  AS jobs_with_attempts,
       count(*) FILTER (WHERE attempts > 1)                                      AS jobs_recovered,
       count(*) FILTER (WHERE succeeded > 1)                                      AS jobs_executed_twice,
       count(*) FILTER (WHERE succeeded + failed > 1)                             AS jobs_completed_twice_any,
       (SELECT count(*) FROM event_envelopes WHERE event_type = 'task.recovery_started')
                                                                                  AS recovery_events,
       (SELECT count(*) FROM event_envelopes WHERE event_type = 'task.recovery_deferred_by_signals')
                                                                                  AS deferral_events
FROM per_job;

\echo ''
\echo '== 2. the cost side: did the arm delay anything that mattered? =='
\echo '   a deferral followed by no recovery is the GOOD outcome -- the worker'
\echo '   was alive and finished its own work. A deferral followed by a'
\echo '   recovery is a delay the method added, and delay_added_s is its size.'
SELECT CASE WHEN r.recovery_at IS NULL THEN 'deferred, never recovered (worker finished)'
            ELSE 'deferred, then recovered anyway' END                 AS outcome,
       count(*)                                                        AS jobs,
       round(avg(extract(epoch FROM r.recovery_at - d.first_deferral))::numeric, 1) AS avg_delay_added_s,
       round(max(extract(epoch FROM r.recovery_at - d.first_deferral))::numeric, 1) AS max_delay_added_s
FROM (
  SELECT job_id, min(occurred_at) AS first_deferral
  FROM event_envelopes WHERE event_type = 'task.recovery_deferred_by_signals' GROUP BY job_id
) d
LEFT JOIN (
  SELECT job_id, min(occurred_at) AS recovery_at
  FROM event_envelopes WHERE event_type = 'task.recovery_started' GROUP BY job_id
) r ON r.job_id = d.job_id
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 3. throughput, so an arm cannot win by doing less work =='
\echo '   every arm must show roughly the same completed count over roughly the'
\echo '   same span. A large difference means the arms were not given identical'
\echo '   workloads and the comparison is void.'
SELECT count(*) FILTER (WHERE status = 'Succeeded')                     AS succeeded,
       count(*) FILTER (WHERE status = 'Failed')                        AS failed,
       count(*) FILTER (WHERE status IN ('Claimed','Started'))          AS still_open,
       min(started_at)                                                  AS run_from,
       max(COALESCE(finished_at, started_at))                           AS run_to,
       round(extract(epoch FROM max(COALESCE(finished_at, started_at)) - min(started_at))/60.0, 1) AS minutes
FROM attempts WHERE deleted_at IS NULL;

\echo ''
\echo '== 4. recovery latency for this arm =='
WITH rec AS (
  SELECT job_id, min(occurred_at) AS recovery_at
  FROM event_envelopes WHERE event_type = 'task.recovery_started' GROUP BY job_id
),
f AS (
  SELECT DISTINCT ON (job_id) job_id, started_at
  FROM attempts WHERE deleted_at IS NULL ORDER BY job_id, started_at
)
SELECT count(*)                                                                  AS recoveries,
       round(percentile_cont(0.5) WITHIN GROUP (
         ORDER BY extract(epoch FROM r.recovery_at - f.started_at))::numeric, 1)  AS p50_s,
       round(percentile_cont(0.9) WITHIN GROUP (
         ORDER BY extract(epoch FROM r.recovery_at - f.started_at))::numeric, 1)  AS p90_s
FROM rec r JOIN f ON f.job_id = r.job_id;

\echo ''
\echo '== 5. score distribution against the decision threshold =='
\echo '   if every score sits on one side of RECOVERY_DEFER_SCORE then the'
\echo '   threshold is doing nothing and the arm is the baseline in disguise.'
SELECT round(score::numeric, 1) AS score_bucket,
       count(*)                 AS samples,
       count(*) FILTER (WHERE heartbeat_age_ms > 30000) AS of_which_heartbeat_stale
FROM worker_signal_samples
GROUP BY 1 ORDER BY 1;

\echo ''
\echo '== 6. per worker, so one bad worker cannot carry the whole result =='
SELECT s.worker_id,
       count(*)                                           AS sweeps,
       round(avg(s.score)::numeric, 3)                     AS avg_score,
       round(max(s.score)::numeric, 3)                     AS max_score,
       count(*) FILTER (WHERE s.heartbeat_age_ms > 30000)  AS sweeps_heartbeat_stale
FROM worker_signal_samples s
GROUP BY s.worker_id ORDER BY s.worker_id;
