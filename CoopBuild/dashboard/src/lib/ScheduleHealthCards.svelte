<script lang="ts">
    import { startRefresh } from "./refresh";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getSchedules, getAlerts, type ScheduleDefinition, type ScheduleRunSummary } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { overviewRefreshTick, scheduleRefreshTick } from "../lib/liveRefreshStores";

    let schedules: ScheduleDefinition[] = [];
    let missedCount = 0;
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    async function loadSchedules() {
        isFetching = true;
        try {
            const res = await getSchedules();
            schedules = res.schedules;
            error = null;

            // REAL number, not derived client-side -- same countByStatus
            // pattern as Run Health's lost/stuck cards.
            const alertRes = await getAlerts(`?alert_type=SCHEDULE_MISSED&status=OPEN&limit=1&offset=0`);
            missedCount = alertRes.page.total ?? 0;
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
        }
    }

    onMount(() => {
        loadSchedules();
        stopRefresh = startRefresh(loadSchedules, { gaugeEveryMs: 30000 });
    });

    onDestroy(() => stopRefresh?.());

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: false });

    // RFC-009 §25: the server counts late starts, failures and drift over each schedule's recent runs (GET /schedules run_summary);
    // this only adds the per-schedule numbers up.
    $: summaries = schedules.map(s => s.run_summary).filter((x): x is ScheduleRunSummary => !!x);
    $: lateStartsCount = summaries.reduce((n, x) => n + x.late_starts, 0);
    $: recentFailuresCount = summaries.reduce((n, x) => n + x.failed, 0);
    $: worstStartDrift = summaries.reduce((m, x) => Math.max(m, x.worst_start_drift_seconds), 0);
    $: lateThreshold = summaries[0]?.late_start_threshold_seconds ?? null;

    // RFC-010 §22: Overview starts ONE live connection for the whole page and
    // bumps this; every card on it reloads instead of waiting for its own 10s
    // poll. Same shape WorkerHealthCards/QueueHealthCards already use. Guarded
    // on > 0 so the initial store value never triggers a duplicate first load.
    let lastOverviewTick = 0;
    $: if ($overviewRefreshTick !== lastOverviewTick) {
        lastOverviewTick = $overviewRefreshTick;
        if (lastOverviewTick > 0) loadSchedules();
    }

    // the Schedules page's own live connection (it had none, so these cards only refreshed while Overview was open)
    let lastScheduleTick = 0;
    $: if ($scheduleRefreshTick !== lastScheduleTick) {
        lastScheduleTick = $scheduleRefreshTick;
        if (lastScheduleTick > 0) loadSchedules();
    }
</script>

<h3>Schedule Health</h3>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <div class="cards">
        <div class="card">
            <span>Late Starts</span>
            <strong>{lateStartsCount}</strong>
            <small>{lateThreshold !== null ? `start drift over ${lateThreshold}s` : "start drift"}, across recent runs</small>
        </div>

        <div class="card">
            <span>Missed Schedules</span>
            <strong>{missedCount}</strong>
        </div>

        <div class="card">
            <span>Worst Schedule Drift</span>
            <strong>{worstStartDrift.toFixed(0)}s</strong>
        </div>

        <div class="card">
            <span>Recent Recurring-Run Failures</span>
            <strong>{recentFailuresCount}</strong>
        </div>
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .cards { display: grid; grid-template-columns: repeat(4, 1fr); gap: 16px; }
    .card { padding: 18px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { display: block; margin-bottom: 6px; font-size: 13px; font-weight: 500; color: var(--text-muted); }
    .card strong { font-size: 28px; font-weight: 600; letter-spacing: -0.02em; color: var(--text); display: block; }
    .card small { color: var(--text-muted); font-size: 11px; }
</style>