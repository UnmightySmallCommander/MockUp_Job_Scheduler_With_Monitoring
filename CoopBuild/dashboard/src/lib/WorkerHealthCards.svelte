<script lang="ts">
    import { startRefresh } from "./refresh";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getWorkers, type WorkerListItem } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { workerRefreshTick } from "../lib/liveRefreshStores";

    // Two thresholds, not one -- is_stale alone is a 2-state signal
    // (fresh/stale), but the RFC wants 3 (online/degraded/offline). A worker
    // just past the stale threshold is "degraded" (still probably alive,
    // heartbeat is late); one well past it is "offline" (assume it's gone).
    import { workerStatusOf } from "./thresholds";
    import type { WorkerStatus } from "./componentView";
    import { heldSummary } from "./workerView";

    let workers: WorkerListItem[] = [];
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    function workerStatus(w: WorkerListItem): WorkerStatus {
        return workerStatusOf(w);
    }

    async function loadWorkers() {
        isFetching = true;
        try {
            const res = await getWorkers();
            workers = res.workers;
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
        loadWorkers();
        stopRefresh = startRefresh(loadWorkers, { gaugeEveryMs: 10000 });
    });

    onDestroy(() => {
        stopRefresh?.();
    });

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: false });

    // RFC-009 S17 / RFC-010 S22: one shared connection per PAGE (see Workers.svelte/Queues.svelte) bumps this; every component on the page reloads.
    let lastTick = 0;
    $: if ($workerRefreshTick !== lastTick) {
        lastTick = $workerRefreshTick;
        if (lastTick > 0) loadWorkers();
    }

    $: onlineCount = workers.filter(w => workerStatus(w) === "online").length;
    $: degradedCount = workers.filter(w => workerStatus(w) === "degraded").length;
    $: offlineCount = workers.filter(w => workerStatus(w) === "offline").length;

    $: held = heldSummary(workers);

    $: totalRunning = workers.reduce((sum, w) => sum + w.RunningAttempts, 0);
    $: totalCapacity = workers.reduce((sum, w) => sum + w.Capacity, 0);
    $: utilizationPercent = totalCapacity > 0 ? (totalRunning / totalCapacity) * 100 : 0;
</script>

<h3>Worker Health</h3>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <div class="cards">
        <div class="card">
            <span>Online / Degraded / Offline</span>
            <strong>{onlineCount} / {degradedCount} / {offlineCount}</strong>
        </div>

        <div class="card">
            <span>Capacity Utilization</span>
            <strong>{utilizationPercent.toFixed(0)}%</strong>
            <small>{totalRunning} / {totalCapacity} slots in use</small>
        </div>

        <div class="card" class:alarm={held.attempts > 0}>
            <span>Held by Offline Workers</span>
            <strong>{held.attempts}</strong>
            <small>{held.attempts === 0
                ? "no attempt is held by an offline worker"
                : `attempt(s) still Claimed or Started on ${held.workers} offline worker(s): the lost-run candidates`}</small>
        </div>
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .cards { display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; }
    .card { padding: 18px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { display: block; margin-bottom: 6px; font-size: 13px; font-weight: 500; color: var(--text-muted); }
    .card strong { font-size: 28px; font-weight: 600; letter-spacing: -0.02em; color: var(--text); display: block; }
    .card small { color: var(--text-muted); font-size: 11px; }
    .alarm { border-color: var(--error-200); background: var(--error-50); }
</style>