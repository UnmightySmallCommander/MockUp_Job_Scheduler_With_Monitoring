<script lang="ts">
    import SortControl from "./SortControl.svelte";
    import Interpretation from "./Interpretation.svelte";
    import { parseSort, sortBy } from "./sortView";
    import { activateOnKey } from "./a11y";
    import { startRefresh } from "./refresh";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getWorkers, getWorkerDetail, type WorkerListItem, type WorkerDetailResponse } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import JsonTree from "../lib/JsonTree.svelte";
    import { currentPath, parsePath, updateParams } from "../lib/router";
    import { workerRefreshTick } from "../lib/liveRefreshStores";
    import { revisionLabel, type WorkerStatus } from "../lib/componentView";
    import { workerStatusOf } from "./thresholds";
    import { uptimeLabel, processLabel, queuesLabel, heldLabel, policyOutdated } from "./workerView";


    let workers: WorkerListItem[] = [];
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let partialNote: string | null = null;
    let detailFailures: string[] = [];
    $: partialNote = detailFailures.length > 0 ? `per-worker attempt and alert counts for ${detailFailures.length} worker(s)` : null;
    let isFetching = false;

    let attemptCounts: Record<string, { completions: number; failures: number; active: number }> = {};
    let alertCounts: Record<string, number> = {};

    let expandedWorker: string | null = null;
    let detail: WorkerDetailResponse | null = null;
    let detailLoading = false;
    let detailError: string | null = null;

    let workerIdFilter = "";
    let statusFilter: "" | "online" | "degraded" | "offline" = "";
    let hostnameFilter = "";

    let unsubscribePath: (() => void) | undefined;
    
    function syncFiltersFromUrl() {
        const { params } = parsePath($currentPath);
        workerIdFilter = params.get("worker_id") ?? "";
        statusFilter = (params.get("status") as typeof statusFilter) ?? "";
        hostnameFilter = params.get("hostname") ?? "";
    }
    
    function commitFilters() {
        updateParams({
            worker_id: workerIdFilter,
            status: statusFilter,
            hostname: hostnameFilter,
        });
}

    // Batch 7: ?sort= (client-side -- the workers list is small and arrives whole).
    const WORKER_SORTS = [
        { key: "worker", label: "Worker" }, { key: "status", label: "Status" }, { key: "heartbeat", label: "Last heartbeat" },
        { key: "utilization", label: "Utilization" }, { key: "hostname", label: "Hostname" },
    ];
    $: workerSort = parseSort(parsePath($currentPath).params.get("sort"), WORKER_SORTS.map((o) => o.key));
    $: sortedWorkers = sortBy(visibleWorkers, workerSort, {
        worker: (w) => w.WorkerId, status: (w) => workerStatus(w), heartbeat: (w) => new Date(w.LastHeartbeat).getTime(),
        utilization: (w) => utilization(w), hostname: (w) => w.Hostname,
    });

    $: visibleWorkers = workers.filter(w => {
        if (workerIdFilter && !w.WorkerId.toLowerCase().includes(workerIdFilter.toLowerCase())) return false;
        if (statusFilter && workerStatus(w) !== statusFilter) return false;
        if (hostnameFilter &&!(w.Hostname ?? "").toLowerCase().includes(hostnameFilter.toLowerCase())) {return false;}
        return true;
    });

    function heartbeatAgeSeconds(w: WorkerListItem): number {
        return (Date.now() - new Date(w.LastHeartbeat).getTime()) / 1000;
    }

    // RFC-005 §7: the backend derives health with the same thresholds the monitoring sweep uses, so this prefers it. The age-based
    // answer below is only the fallback for an older backend that sends none.
    function workerStatus(w: WorkerListItem): WorkerStatus {
        return workerStatusOf(w);
    }

    function utilization(w: WorkerListItem): number {
        return w.Capacity > 0 ? (w.RunningAttempts / w.Capacity) * 100 : 0;
    }

    async function backfillWorkerCounts(workerId: string) {
        try {
            const res = await getWorkerDetail(workerId);
            attemptCounts[workerId] = {
                completions: res.worker.recent_completions?.length ?? 0,
                failures: res.worker.recent_failures?.length ?? 0,
                active: res.worker.active_attempts?.length ?? 0,
            };
            alertCounts[workerId] = res.worker.active_alert_count ?? 0;
        } catch {
            // leave undefined -- table shows "..." and the page says it is partial
            if (!detailFailures.includes(workerId)) detailFailures = [...detailFailures, workerId];
        }
    }

    async function loadWorkers() {
        isFetching = true;
        try {
            const res = await getWorkers();
            workers = res.workers;
            detailFailures = [];
            error = null;

            for (const w of workers) {
                backfillWorkerCounts(w.WorkerId);
            }
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
        }
    }

    onMount(() => {
        syncFiltersFromUrl();
    
        unsubscribePath = currentPath.subscribe(() => {
            syncFiltersFromUrl();   // no refetch needed, visibleWorkers is reactive
        });
    
        loadWorkers();
        stopRefresh = startRefresh(loadWorkers, { gaugeEveryMs: 10000 });
    });

    onDestroy(() => {
        unsubscribePath?.();
        stopRefresh?.();
    });

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isPartial: partialNote !== null,  isFetching, error, isEmpty: workers.length === 0 });

    // RFC-009 S17 / RFC-010 S22: one shared connection per PAGE (see Workers.svelte/Queues.svelte) bumps this; every component on the page reloads.
    let lastTick = 0;
    $: if ($workerRefreshTick !== lastTick) {
        lastTick = $workerRefreshTick;
        if (lastTick > 0) loadWorkers();
    }

    async function toggleExpanded(workerId: string) {
        if (expandedWorker === workerId) {
            expandedWorker = null;
            return;
        }
        expandedWorker = workerId;
        detailLoading = true;
        detailError = null;
        detail = null;

        try {
            detail = await getWorkerDetail(workerId);
        } catch (e) {
            detailError = errorMessage(e);
        } finally {
            detailLoading = false;
        }
    }
</script>

<div class="filter-bar">
    <label>
        Worker ID:
        <input type="text" bind:value={workerIdFilter} placeholder="e.g. Consumer" on:change={commitFilters}/>
    </label>
    <label>
        Status:
        <select bind:value={statusFilter} on:change={commitFilters}>
            <option value="">All</option>
            <option value="online">Online</option>
            <option value="degraded">Degraded</option>
            <option value="offline">Offline</option>
        </select>
    </label>
    <label>
        Hostname:
        <input type="text" bind:value={hostnameFilter} on:change={commitFilters}/>
    </label>
</div>

<div class="filter-bar"><SortControl options={WORKER_SORTS} /></div>

<div class="worker-table">
    <div class="worker-row header">
        <span>Worker</span>
        <span>Status</span>
        <span>Last Heartbeat</span>
        <span>Process</span>
        <span>Queues</span>
        <span>Uptime</span>
        <span>Capacity</span>
        <span>Active Attempts</span>
        <span>Utilization</span>
        <span>Completions</span>
        <span>Failures</span>
        <span>Alerts</span>
        <span>Hostname</span>
    </div>

    {#if showsData(state)}
        <DataStateNote {state} message={errorMessage(error)} {partialNote} />
        {#each sortedWorkers as w (w.WorkerId)}
            <div
                class="worker-row clickable"
                on:click={() => toggleExpanded(w.WorkerId)}
                role="button"
                tabindex="0"
                on:keydown={(e) => activateOnKey(e, () => toggleExpanded(w.WorkerId))}
            >
                <span class="worker-id">{w.WorkerId}</span>
                <span class="status-cell"><span class="badge" class:online={workerStatus(w) === "online"} class:degraded={workerStatus(w) === "degraded"} class:offline={workerStatus(w) === "offline"} title={`${w.health_reason ?? ""}${w.build_revision !== undefined ? ` · build ${revisionLabel(w.build_revision)}` : ""}`.trim()}>
                    {workerStatus(w)}
                </span><Interpretation basis={w.health_reason ?? "heartbeat age against the offline thresholds"} />
                    {#if heldLabel(w.held_attempts)}<span class="badge held" title="attempts still Claimed or Started on this offline worker: lost-run candidates">{heldLabel(w.held_attempts)}</span>{/if}
                    {#if policyOutdated(w)}<span class="badge stale-policy" title="this process is still on an older PII policy than the last activation: restart it">old policy</span>{/if}
                </span>
                <span>{heartbeatAgeSeconds(w).toFixed(0)}s ago</span>
                <span class="mono">{processLabel(w.process_id)}</span>
                <span class="mono" title={w.component_type ?? ""}>{queuesLabel(w.queues)}</span>
                <span>{uptimeLabel(w.uptime_seconds)}</span>
                <span>{w.Capacity}</span>
                <span>{attemptCounts[w.WorkerId]?.active ?? "…"}</span>
                <span>{utilization(w).toFixed(0)}%</span>
                <span>{attemptCounts[w.WorkerId]?.completions ?? "…"}</span>
                <span>{attemptCounts[w.WorkerId]?.failures ?? "…"}</span>
                <span>{alertCounts[w.WorkerId] ?? "…"}</span>
                <span>{w.Hostname || "—"}</span>
            </div>

            {#if expandedWorker === w.WorkerId}
                <div class="worker-detail">
                    {#if detailLoading}
                        <p class="status">Loading...</p>
                    {:else if detailError}
                        <p class="status error">{detailError}</p>
                    {:else if detail}
                        {#if (detail.worker.held_by_offline ?? []).length > 0}
                            <div class="held-box">
                                <strong>Held by an offline worker</strong>
                                <p>These attempts are still Claimed or Started, but the worker holding them is offline. They are the lost-run candidates.</p>
                                <ul>
                                    {#each detail.worker.held_by_offline ?? [] as a (a.AttemptId)}
                                        <li><span class="mono">{a.JobId}</span> · {a.Status}</li>
                                    {/each}
                                </ul>
                            </div>
                        {/if}
                        <JsonTree value={detail.worker} />
                    {/if}
                </div>
            {/if}
        {/each}
    {:else}
        <DataStateBanner {state} message={errorMessage(error)} />
    {/if}

    <details>
        <summary>Debug JSON</summary>
        <pre>{JSON.stringify(workers, null, 2)}</pre>
    </details>
</div>


<style>
    .worker-table { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); overflow-x: auto; }
    .worker-row {
        display: grid;
        grid-template-columns: 1.2fr 1fr 1fr 0.7fr 1.2fr 0.8fr 0.8fr 1fr 0.9fr 1fr 0.8fr 0.7fr 1fr;
        gap: 12px;
        padding: 10px 16px;
        border-top: 1px solid var(--border);
        font-size: 13px;
        align-items: center;
    }
    .worker-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .worker-row.clickable { cursor: pointer; }
    .worker-row.clickable:hover { background: var(--surface-subtle); }
    .worker-id { font-family: monospace; }
    .mono { font-family: monospace; font-size: 12px; overflow-wrap: anywhere; }

    .badge { display: inline-block; padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: 500; width: fit-content; }
    .badge.online { background: var(--success-50); color: var(--success-700); }
    .badge.degraded { background: var(--warning-50); color: var(--warning-700); }
    .badge.offline { background: var(--error-50); color: var(--error-700); }
    .badge.held { background: var(--error-700); color: var(--surface); margin-left: 4px; }
    .badge.stale-policy { background: var(--warning-50); color: var(--warning-700); margin-left: 4px; }
    .held-box { margin-bottom: 12px; padding: 10px 14px; border: 1px solid var(--error-200); background: var(--error-50); border-radius: var(--radius-sm); }
    .held-box p { margin: 4px 0; font-size: 12px; color: var(--error-700); }
    .held-box ul { margin: 4px 0 0 18px; padding: 0; }

    .status { padding: 16px; text-align: center; color: var(--text-secondary); }
    .status.error { color: var(--error-700); }

    .worker-detail { padding: 16px 24px; background: var(--surface-subtle); border-top: 1px solid var(--border); font-size: 13px; }

    .filter-bar { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; padding: 16px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-xs); margin-bottom: 16px; }
    .filter-bar label { display: flex; flex-direction: column; font-size: 12px; font-weight: 500; color: var(--text-secondary); gap: 5px; }
    .filter-bar input, .filter-bar select { padding: 6px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); }
</style>