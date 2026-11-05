<script lang="ts">
    import { startRefresh } from "./refresh";
    import { piiRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "./stores";
    import { getPIISummary, getRuns } from "./api";
    import { deriveState, errorMessage } from "./dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "./DataStateBanner.svelte";

    let byType: Record<string, number> = {};
    let byAction: Record<string, number> = {};
    let byRule: Record<string, number> = {};
    let scanFailureCount = 0;
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;
    let runsWithFindingsCount = 0;

    async function loadCards() {
        isFetching = true;
        try {
            // RFC-009 §25: counted by the server over every finding (GET /pii/findings/summary), not over the newest 200 the browser fetched.
            const res = await getPIISummary();
            byType = res.by_type;
            byAction = res.by_action;
            byRule = res.by_rule;
            runsWithFindingsCount = res.runs_with_findings;

            // scan failures ARE derivable -- this lives on Task, not on the
            // PII finding itself, so it's a separate call.
            const scanRes = await getRuns(`?pii_scan_status=SCAN_ERROR&limit=1&offset=0`);
            scanFailureCount = scanRes.page.total ?? 0;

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
        loadCards();
        stopRefresh = startRefresh(loadCards, { ticks: [piiRefreshTick], gaugeEveryMs: 30000 });
    });

    onDestroy(() => stopRefresh?.());

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: false });
</script>

<h3>PII</h3>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <div class="cards">
         <div class="card">
            <span>Runs With Findings</span>
            <strong>{runsWithFindingsCount}</strong>
            <small>distinct runs, counted by the server over every finding</small>
        </div>

        <div class="card">
            <span>Findings by Type</span>
            <div class="breakdown">
                {#each Object.entries(byType) as [type, count]}
                    <span class="pill">{type}: {count}</span>
                {/each}
                {#if Object.keys(byType).length === 0}<span>None</span>{/if}
            </div>
        </div>

        <div class="card">
            <span>Policy Actions</span>
            <div class="breakdown">
                {#each Object.entries(byAction) as [action, count]}
                    <span class="pill">{action}: {count}</span>
                {/each}
                {#if Object.keys(byAction).length === 0}<span>None</span>{/if}
            </div>
        </div>

        <div class="card">
            <span>Findings by Rule</span>
            <div class="breakdown">
                {#each Object.entries(byRule) as [rule, count]}
                    <span class="pill">{rule}: {count}</span>
                {/each}
                {#if Object.keys(byRule).length === 0}<span>None</span>{/if}
            </div>
        </div>

        <div class="card">
            <span>Scan Failures / Incomplete Scans</span>
            <strong>{scanFailureCount}</strong>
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
    .gap-card { background: var(--surface-subtle); }
    .breakdown { display: flex; flex-direction: column; gap: 4px; }
    .pill {
        display: inline-block; padding: 4px 8px; border-radius: var(--radius-pill);
        font-size: 12px; font-weight: bold; background: var(--border); width: fit-content;
    }
</style>