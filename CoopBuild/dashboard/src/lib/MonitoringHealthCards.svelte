<script lang="ts">
    import { startRefresh } from "./refresh";
    import { monitoringRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getMonitoringHealth, type MonitoringHealthResponse } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { overviewRefreshTick } from "../lib/liveRefreshStores";

    let data: MonitoringHealthResponse | null = null;
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    async function load() {
        isFetching = true;
        try {
            data = await getMonitoringHealth();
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
        load();
        stopRefresh = startRefresh(load, { ticks: [monitoringRefreshTick], gaugeEveryMs: 10000 });
    });

    onDestroy(() => stopRefresh?.());

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: false });

    type SubsystemFreshnessLike = { available: boolean; lag_seconds?: number } | undefined;

    function findSubsystem(name: string) {
        return data?.subsystems.find(s => s.subsystem === name);
    }

    function fmtLag(s: SubsystemFreshnessLike): string {
        if (!s || !s.available) return "unavailable";
        return `${s.lag_seconds!.toFixed(0)}s ago`;
    }

    // RFC-010 §22: Overview starts ONE live connection for the whole page and
    // bumps this; every card on it reloads instead of waiting for its own 10s
    // poll. Same shape WorkerHealthCards/QueueHealthCards already use. Guarded
    // on > 0 so the initial store value never triggers a duplicate first load.
    let lastOverviewTick = 0;
    $: if ($overviewRefreshTick !== lastOverviewTick) {
        lastOverviewTick = $overviewRefreshTick;
        if (lastOverviewTick > 0) load();
    }
</script>

<h3>Monitoring Health</h3>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    {@const ingest = findSubsystem("Event Ingestion")}
    {@const projection = findSubsystem("Projection")}
    {@const redis = findSubsystem("Redis Queue Inspection")}
    {@const alertEval = findSubsystem("Alert Evaluation")}

    <div class="cards">
        <div class="card" class:stale={ingest && !ingest.available}>
            <span>Event Ingestion</span>
            <strong>{fmtLag(ingest)}</strong>
        </div>

        <div class="card" class:stale={projection && !projection.available}>
            <span>Projection Freshness</span>
            <strong>{fmtLag(projection)}</strong>
        </div>

        <div class="card" class:stale={redis && !redis.available}>
            <span>Redis Inspection Freshness</span>
            <strong>{fmtLag(redis)}</strong>
        </div>

        <div class="card unavailable">
            <span>Alert-Evaluation Freshness</span>
            <strong>—</strong>
            <small>{alertEval?.unavailable_reason}</small>
        </div>

        <div class="card gap-card">
            <span>Known Monitoring Gaps</span>
            <ul>
                {#each data?.known_gaps ?? [] as gap}
                    <li>{gap}</li>
                {/each}
            </ul>
        </div>
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .cards { display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; }
    .card { padding: 18px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { display: block; margin-bottom: 6px; font-size: 13px; font-weight: 500; color: var(--text-muted); }
    .card strong { font-size: 24px; font-weight: 600; letter-spacing: -0.02em; color: var(--text); display: block; }
    .card small { color: var(--text-muted); font-size: 11px; }
    .card.stale { border-color: var(--error-200); background: var(--error-50); }
    .card.unavailable { background: var(--surface-subtle); }
    .gap-card { grid-column: span 3; background: var(--surface-subtle); }
    .gap-card ul { margin: 4px 0 0; padding-left: 18px; font-size: 12px; color: var(--text-secondary); }
    .gap-card li { margin-bottom: 4px; }
</style>