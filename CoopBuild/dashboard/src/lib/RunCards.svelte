<script lang="ts">
    import { startRefresh } from "./refresh";
    import { runRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled, timeRange } from "../lib/stores";
    import { getRuns, getAlerts, getOverview } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import Icon from "../lib/Icon.svelte";
    import { createdFromParam } from "../lib/timeRange";
    import { overviewRefreshTick } from "../lib/liveRefreshStores";
 
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let partialNote: string | null = null;
    let retryingFallback = false;
    $: partialNote = retryingFallback ? "the live retrying-chains count is unavailable, so Retrying shows runs on a retry instead" : null;
    let isFetching = false;
    let error: unknown = null;

    // CONFIRM THESE against Debug JSON before trusting the counts below —
    // these are a guess at RunListItem.CurrentStatus's vocabulary, not
    // confirmed. If wrong, every card silently shows 0, not an error.
    const STATUS_SUCCEEDED = "Completed";
    const STATUS_FAILED = "Failed";
    const STATUS_RUNNING = "Running";
    const STATUS_QUEUED = "Queued";
    const STATUS_BLOCKED = "Blocked"; // RFC-006 §11 BLOCK: stored for the record, never queued

    let counts = {
        succeeded: 0,
        failed: 0,
        running: 0,
        queued: 0,
        blocked: 0,
        retrying: 0,
    };
    let lostStuckCount: number
    let failureRate: number | null = null;

    let stopRefresh: (() => void) | undefined;

    // "&created_from=..." for the selected range, or "" for "all" (no lower bound). The window
    // lengths live in lib/timeRange.ts so this screen, RunList and the charts cannot drift apart.
    function getTimeRangeParam(): string {
        return createdFromParam($timeRange);
    }

    // one cheap call per status: limit=1 means almost no payload, we only
    // want page.total. This is what avoids needing RunListItem's field
    // casing to be correct at all.
    async function countByStatus(status: string): Promise<number> {
        const res = await getRuns(`?execution_state=${status}&limit=1&offset=0${getTimeRangeParam()}`);
        return res.page.total ?? 0;
    }

    // Batch 7 (RFC-010 §22): the server counts chains that are waiting on or running a retry RIGHT NOW. An older backend does not send
    // the number, so the old "runs on a retry" count stands in for it.
    async function countRetrying(): Promise<number> {
        try {
            const o = await getOverview();
            if (typeof o.retrying_chains === "number") {
                retryingFallback = false;
                return o.retrying_chains;
            }
        } catch {
            /* fall through to the older count, and say so (PARTIAL) */
        }
        retryingFallback = true;
        const res = await getRuns(`?retry_index=1&limit=1&offset=0${getTimeRangeParam()}`);
        return res.page.total ?? 0;
    }

    async function countLostStuckAlerts(): Promise<number> {
        const res = await getAlerts(`?alert_type=RUN_LOST,RUN_STUCK&status=OPEN&limit=1&offset=0${getTimeRangeParam()}`);
        return res.page.total ?? 0;
    }

    async function countOpenAlertsByType(alertType: string): Promise<number> {
        const res = await getAlerts(`?alert_type=${alertType}&status=OPEN&limit=1&offset=0${getTimeRangeParam()}`);
        return res.page.total ?? 0;
    }

    async function loadCounts() {
        isFetching = true;
        try {
            const [succeeded, failed, running, queued, blocked, retrying, runLost, runStuck] = await Promise.all([
                countByStatus(STATUS_SUCCEEDED),
                countByStatus(STATUS_FAILED),
                countByStatus(STATUS_RUNNING),
                countByStatus(STATUS_QUEUED),
                countByStatus(STATUS_BLOCKED),
                countRetrying(),
                countOpenAlertsByType("RUN_LOST"),
                countOpenAlertsByType("RUN_STUCK"),
            ]);

            counts = { succeeded, failed, running, queued, blocked, retrying };
            lostStuckCount = runLost + runStuck;

            const total = succeeded + failed;
            failureRate = total > 0 ? (failed / total) * 100 : null;

            error = null;
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
        }
    }

    onMount(() => {
        loadCounts();
        stopRefresh = startRefresh(loadCounts, { ticks: [runRefreshTick], gaugeEveryMs: 30000 });
    });

    onDestroy(() => stopRefresh?.());

    $: if ($timeRange) loadCounts();

    $: state = deriveState({
        hasLoadedOnce,
        hasLoadedSuccessfully,
        isPartial: partialNote !== null,
        
        isFetching,
        error,
        isEmpty: false,   // cards always have a value, even if it's 0
    });

    // RFC-010 §22: Overview starts ONE live connection for the whole page and
    // bumps this; every card on it reloads instead of waiting for its own 10s
    // poll. Same shape WorkerHealthCards/QueueHealthCards already use. Guarded
    // on > 0 so the initial store value never triggers a duplicate first load.
    let lastOverviewTick = 0;
    $: if ($overviewRefreshTick !== lastOverviewTick) {
        lastOverviewTick = $overviewRefreshTick;
        if (lastOverviewTick > 0) loadCounts();
    }
</script>

<h3>Run Health</h3>

    {#if showsData(state)}
        <DataStateNote {state} message={errorMessage(error)} {partialNote} />
        <div class="cards">
            <div class="card">
                <span class="tile ok"><Icon name="check" /></span>
                <span>Succeeded</span><strong class="v-ok">{counts.succeeded}</strong>
            </div>
            <div class="card">
                <span class="tile bad"><Icon name="x" /></span>
                <span>Failed</span><strong class:v-bad={counts.failed > 0}>{counts.failed}</strong>
            </div>
            <div class="card">
                <span class="tile info"><Icon name="play" /></span>
                <span>Running</span><strong>{counts.running}</strong>
            </div>
            <div class="card">
                <span class="tile neutral"><Icon name="clock" /></span>
                <span>Waiting / Queued</span><strong>{counts.queued}</strong>
            </div>
            <div class="card">
                <span class="tile purple"><Icon name="shield" /></span>
                <span>Blocked by PII policy</span><strong>{counts.blocked}</strong>
            </div>
            <div class="card">
                <span class="tile warn"><Icon name="refresh" /></span>
                <span>Retrying Chains</span><strong>{counts.retrying}</strong>
            </div>
            <div class="card">
                <span class="tile neutral"><Icon name="percent" /></span>
                <span>Failure Rate</span>
                <strong class:v-bad={failureRate !== null && failureRate >= 30} class:v-warn={failureRate !== null && failureRate >= 10 && failureRate < 30}>
                    {failureRate !== null ? `${failureRate.toFixed(1)}%` : "—"}
                </strong>
            </div>
            <div class="card">
                <span class="tile warn"><Icon name="warning" /></span>
                <span>Lost / Stuck Annotations</span>
                <strong class:v-warn={lostStuckCount > 0}>{lostStuckCount}</strong>
            </div>
        </div>
    {:else}
        <DataStateBanner {state} message={errorMessage(error)} />
    {/if}

<style>
    .cards {
        display: grid;
        grid-template-columns: repeat(4, 1fr);
        gap: 20px;
    }
    .tile {
        display: grid !important;
        place-items: center;
        width: 40px;
        height: 40px;
        margin-bottom: 14px !important;
        border-radius: var(--radius);
        background: var(--surface-muted);
        color: var(--text-secondary);
    }
    .tile.ok { background: var(--success-50); color: var(--success-700); }
    .tile.bad { background: var(--error-50); color: var(--error-700); }
    .tile.info { background: var(--info-50); color: var(--info-700); }
    .tile.warn { background: var(--warning-50); color: var(--warning-700); }
    .tile.purple { background: var(--purple-50); color: var(--purple-700); }
    .tile.neutral { background: var(--surface-muted); color: var(--text-secondary); }

    /* Colour on a value, only where the number itself is good or bad news. A zero failure count
       stays ink-coloured: painting "0 failed" red would make a healthy system look alarming. */
    .card strong.v-ok { color: var(--success-700); }
    .card strong.v-bad { color: var(--error-700); }
    .card strong.v-warn { color: var(--warning-700); }
    .card { padding: 18px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { display: block; margin-bottom: 6px; font-size: 13px; font-weight: 500; color: var(--text-muted); }
    .card strong { font-size: 28px; font-weight: 600; letter-spacing: -0.02em; color: var(--text); }
    .gap-card { background: var(--surface-subtle); }
    .gap-card small { display: block; margin-top: 8px; color: var(--text-muted); font-size: 11px; }
</style>