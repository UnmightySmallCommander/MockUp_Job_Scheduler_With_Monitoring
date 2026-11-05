<script lang="ts">
    import { startRefresh } from "./refresh";
    import { alertRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getAlertSummary, type AlertSummary } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { overviewRefreshTick } from "../lib/liveRefreshStores";

    // Same cards logic as Alerts.svelte's old §8.5 section, extracted into
    // its own self-contained fetcher matching every other XHealthCards.svelte
    // -- NOT sharing state with Alerts.svelte, deliberately. This fetches its
    // own copy independently, same as how RunHealthCards and RunList each
    // fetch independently rather than sharing one loaded array. Slightly
    // more network traffic if both are ever on screen together, but zero
    // coupling risk to the filter/URL-sync logic Alerts.svelte already has
    // working and tested.

    let summary: AlertSummary | null = null;
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    async function load() {
        isFetching = true;
        try {
            summary = await getAlertSummary();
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
        stopRefresh = startRefresh(load, { ticks: [alertRefreshTick], gaugeEveryMs: 30000 });
    });

    onDestroy(() => stopRefresh?.());

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: false });

    // RFC-009 §25: counted by the server over every alert (GET /alerts/summary), not over the newest 50 the browser happened to fetch.
    $: activeBySeverity = summary?.active_by_severity ?? {};
    $: newAlertsCount = summary?.new ?? 0;
    $: acknowledgedCount = summary?.acknowledged ?? 0;
    $: highestImpactGroups = (summary?.top_subjects ?? []).map((t): [string, number] => [`${t.subject_type}:${t.subject_id}`, t.active]);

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

<h3>Alerts</h3>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <div class="cards">
        <div class="card">
            <span>Active Alerts by Severity</span>
            <div class="severity-breakdown">
                {#each Object.entries(activeBySeverity) as [sev, count]}
                    <span class="pill" class:critical={sev === "CRITICAL"} class:warning={sev === "WARNING"}>{sev}: {count}</span>
                {/each}
                {#if Object.keys(activeBySeverity).length === 0}<span class="pill">None active</span>{/if}
            </div>
        </div>
        <div class="card"><span>New Alerts (last {summary?.new_window_minutes ?? 15}m)</span><strong>{newAlertsCount}</strong></div>
        <div class="card"><span>Acknowledged Alerts</span><strong>{acknowledgedCount}</strong></div>
        <div class="card">
            <span>Highest-Impact Subjects</span>
            <div class="impact-list">
                {#each highestImpactGroups as [key, count]}
                    <div class="impact-row"><span>{key.replace(":", " ")}</span><span>{count} active</span></div>
                {/each}
                {#if highestImpactGroups.length === 0}<span>None</span>{/if}
            </div>
        </div>
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .cards { display: grid; grid-template-columns: repeat(4, 1fr); gap: 16px; }
    .card { padding: 18px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { display: block; margin-bottom: 6px; font-size: 13px; font-weight: 500; color: var(--text-muted); }
    .card strong { font-size: 28px; font-weight: 600; letter-spacing: -0.02em; color: var(--text); }
    .severity-breakdown { display: flex; flex-direction: column; gap: 4px; }
    .impact-list { display: flex; flex-direction: column; gap: 4px; font-size: 13px; }
    .impact-row { display: flex; justify-content: space-between; }
    .pill { display: inline-block; padding: 4px 8px; border-radius: var(--radius-pill); font-size: 12px; font-weight: bold; background: var(--border); width: fit-content; }
    .critical { background: var(--error-50); color: var(--error-700); }
    .warning { background: var(--warning-50); color: var(--warning-700); }
</style>