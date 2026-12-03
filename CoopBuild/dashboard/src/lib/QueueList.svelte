<script lang="ts">
    import SortControl from "./SortControl.svelte";
    import Interpretation from "./Interpretation.svelte";
    import { parseSort, sortBy } from "./sortView";
    import { activateOnKey } from "./a11y";
    import { startRefresh } from "./refresh";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getQueues, getQueueDetail, getAlerts, type QueueHealth, type QueueDetailResponse } from "../lib/api";
    import AffectedRunsView from "../lib/AffectedRunsView.svelte";
    import JsonTree from "../lib/JsonTree.svelte";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { queueRefreshTick } from "../lib/liveRefreshStores";
    import { currentPath, parsePath, updateParams } from "../lib/router";
    import { formatCount, formatThroughput } from "../lib/componentView";
 
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let partialNote: string | null = null;
    let isFetching = false;
    let error: unknown = null;

    import { queueDegraded } from "./thresholds";

    let queues: QueueHealth[] = [];
    let alertCountFailures: string[] = [];
    $: partialNote = alertCountFailures.length > 0 ? `open-alert counts for ${alertCountFailures.length} queue(s)` : null;
    let alertCounts: Record<string, number> = {};
    let stopRefresh: (() => void) | undefined;

    let expandedQueue: string | null = null;
    let detail: QueueDetailResponse | null = null;
    let detailLoading = false;
    let detailError: string | null = null;

    let affectedRunsQueue: string | null = null;

    let queueNameFilter = "";
    let statusFilter: "" | "healthy" | "degraded" = "";
    let zeroConsumersOnly = false;

    let unsubscribePath: (() => void) | undefined;

    function syncFiltersFromUrl() {
        const { params } = parsePath($currentPath);
        queueNameFilter = params.get("queue_name") ?? "";
        statusFilter = (params.get("status") as typeof statusFilter) ?? "";
        zeroConsumersOnly = params.get("zero_consumers") === "true";
    }

    function commitFilters() {
        updateParams({
            queue_name: queueNameFilter,
            status: statusFilter,
            zero_consumers: zeroConsumersOnly ? "true" : "",
        });
    }

    // Small set, filtered client-side -- same reasoning as WorkerList (RFC-009
    // S9/S16: filter in the browser for small sets, move server-side if the
    // number of queues grows).
    $: visibleQueues = queues.filter((q) => {
        if (queueNameFilter && !q.QueueName.toLowerCase().includes(queueNameFilter.toLowerCase())) return false;
        if (statusFilter && (isDegraded(q) ? "degraded" : "healthy") !== statusFilter) return false;
        if (zeroConsumersOnly && q.ConsumerCount !== 0) return false;
        return true;
    });

    // Batch 7: ?sort= (client-side -- same reasoning as the filters above).
    const QUEUE_SORTS = [
        { key: "name", label: "Queue" }, { key: "pending", label: "Pending" }, { key: "length", label: "Stream length" },
        { key: "oldest", label: "Oldest pending age" }, { key: "consumers", label: "Consumers" },
    ];
    $: queueSort = parseSort(parsePath($currentPath).params.get("sort"), QUEUE_SORTS.map((o) => o.key));
    $: sortedQueues = sortBy(visibleQueues, queueSort, {
        name: (q) => q.QueueName, pending: (q) => q.PendingCount, length: (q) => q.StreamLength,
        oldest: (q) => q.OldestPendingAgeSeconds, consumers: (q) => q.ConsumerCount,
    });

    async function computeAlertCount(queueName: string) {
        try {
            const res = await getAlerts(`?subject_type=QUEUE&subject_id=${queueName}&status=OPEN&limit=1&offset=0`);
            alertCounts[queueName] = res.page.total ?? 0;
        } catch {
            // not 0: a failed count must not read as "no alerts". The cell stays "…" and the page says it is partial.
            if (!alertCountFailures.includes(queueName)) alertCountFailures = [...alertCountFailures, queueName];
        }
    }

    async function loadQueues() {
        isFetching = true;
        try {
            const res = await getQueues();
            queues = res.queues;
            alertCountFailures = [];
            error = null;
            for (const q of queues) {
                computeAlertCount(q.QueueName);
            }
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
        }
    }
 
    $: state = deriveState({
        hasLoadedOnce,
        hasLoadedSuccessfully,
        isPartial: partialNote !== null,
        
        isFetching,
        error,
        isEmpty: queues.length === 0,
    });

    // RFC-009 S17 / RFC-010 S22: one shared connection per PAGE (see Workers.svelte/Queues.svelte) bumps this; every component on the page reloads.
    let lastTick = 0;
    $: if ($queueRefreshTick !== lastTick) {
        lastTick = $queueRefreshTick;
        if (lastTick > 0) loadQueues();
    }

    onMount(() => {
        syncFiltersFromUrl();

        unsubscribePath = currentPath.subscribe(() => {
            syncFiltersFromUrl();   // no refetch needed, visibleQueues is reactive
        });

        loadQueues();
        stopRefresh = startRefresh(loadQueues, { gaugeEveryMs: 10000 });
    });

    onDestroy(() => {
        unsubscribePath?.();
        stopRefresh?.();
    });

    async function toggleExpanded(queueName: string) {
        if (expandedQueue === queueName) {
            expandedQueue = null;
            return;
        }
        expandedQueue = queueName;
        detailLoading = true;
        detailError = null;
        detail = null;

        try {
            detail = await getQueueDetail(queueName);
        } catch (e) {
            detailError = (e as Error).message;
        } finally {
            detailLoading = false;
        }
    }

    function isDegraded(q: QueueHealth): boolean {
        return queueDegraded(q);
    }

    function trendArrow(t: "up" | "down" | "flat" | null | undefined): string {
        if (t === "up") return "↑";
        if (t === "down") return "↓";
        if (t === "flat") return "→";
        return "—";
    }

    function samplingAge(sampledAt: string): string {
        const seconds = Math.round((Date.now() - new Date(sampledAt).getTime()) / 1000);
        return `${seconds}s ago`;
    }
</script>

<div class="filter-bar">
    <label>
        Queue name:
        <input type="text" bind:value={queueNameFilter} placeholder="e.g. tasks:stream" on:change={commitFilters} />
    </label>
    <label>
        Status:
        <select bind:value={statusFilter} on:change={commitFilters}>
            <option value="">All</option>
            <option value="healthy">Healthy</option>
            <option value="degraded">Degraded</option>
        </select>
    </label>
    <label class="checkbox-label">
        <input type="checkbox" bind:checked={zeroConsumersOnly} on:change={commitFilters} />
        Zero consumers only
    </label>
</div>

<div class="filter-bar"><SortControl options={QUEUE_SORTS} /></div>

<div class="queue-table">
    <div class="queue-row header">
        <span>Queue</span>
        <span>Status</span>
        <span>Depth</span>
        <span>Pending</span>
        <span>Oldest Age</span>
        <span>Consumers</span>
        <span>Throughput</span>
        <span>Waiting</span>
        <span>Running</span>
        <span>Incoming</span>
        <span>Failing</span>
        <span>Retries</span>
        <span>Max deliveries</span>
        <span>Ack Rate</span>
        <span>Trend</span>
        <span>Sampled</span>
        <span>Alerts</span>
    </div>

        {#if showsData(state)}
            <DataStateNote {state} message={errorMessage(error)} {partialNote} />
            {#each sortedQueues as q (q.QueueName)}
                <div
                    class="queue-row clickable"
                    on:click={() => toggleExpanded(q.QueueName)}
                    role="button"
                    tabindex="0"
                    on:keydown={(e) => activateOnKey(e, () => toggleExpanded(q.QueueName))}
                >
                    <span class="queue-name">{q.QueueName}</span>
                    <span class="status-cell"><span class="badge" class:degraded={isDegraded(q)}>
                        {isDegraded(q) ? "Degraded" : "Healthy"}
                    </span><Interpretation basis={q.health_reason ?? "pending count against the backlog threshold"} /></span>
                    <span>{q.StreamLength}</span>
                    <span>{q.PendingCount}</span>
                    <span>{q.OldestPendingAgeSeconds}s</span>
                    <span class:zero-consumers={q.ConsumerCount === 0}>{q.ConsumerCount}</span>
                    <span title="Runs that finished (completed or failed) per minute over the last five minutes">{formatThroughput(q.ThroughputPerMinute)}</span>
                    <span title="Jobs in the queue that have not been handed to a worker yet">{formatCount(q.LagCount)}</span>
                    <span title="Runs executing right now">{formatCount(q.RunningCount)}</span>
                    <span title="Jobs published per minute over the last five minutes">{formatThroughput(q.IngressPerMinute)}</span>
                    <span title="Runs that failed per minute over the last five minutes">{formatThroughput(q.FailedPerMinute)}</span>
                    <span title="Retries scheduled per minute over the last five minutes">{formatThroughput(q.RetriesPerMinute)}</span>
                    <span title="Highest delivery count of any pending job; above 1 means a job was handed out again">{formatCount(q.MaxDeliveryCount)}</span>
                    <span class="gap">—</span>
                    <span>{trendArrow(q.trend)}</span>
                    <span>{samplingAge(q.SampledAt)}</span>
                    <span>{alertCounts[q.QueueName] ?? "…"}</span>
                </div>

                {#if expandedQueue === q.QueueName}
                    <div class="queue-detail">
                        {#if detailLoading}
                            <p class="status">Loading...</p>
                        {:else if detailError}
                            <p class="status error">{detailError}</p>
                        {:else if detail}
                            <div class="detail-actions">
                                <button on:click|stopPropagation={() => affectedRunsQueue = q.QueueName}>
                                    View affected runs →
                                </button>
                            </div>

                            <h4>Sample History ({detail.history.length})</h4>
                            <JsonTree value={detail.history} />

                            <p class="gap-note">
                                Throughput and completion/ack rate are not shown — QueueHealth
                                has no field for messages processed or acknowledged, so these
                                cannot be computed from anything currently stored.
                            </p>
                        {/if}
                    </div>
                {/if}
            {/each}
        {:else}
            <DataStateBanner {state} message={errorMessage(error)} />
        {/if}
        {#if showsData(state) || state === "EMPTY"}
            {#if queues.length === 0}
                <p class="status">No queues found.</p>
            {:else if visibleQueues.length === 0}
                <p class="status">No queues match the current filters.</p>
            {/if}
        {/if}
</div>

{#if affectedRunsQueue}
    <AffectedRunsView queueName={affectedRunsQueue} onClose={() => affectedRunsQueue = null} />
{/if}

<style>
    .filter-bar { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; padding: 16px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-xs); margin-bottom: 16px; }
    .filter-bar label { display: flex; flex-direction: column; font-size: 12px; font-weight: 500; color: var(--text-secondary); gap: 5px; }
    .filter-bar input, .filter-bar select { padding: 6px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); }
    .filter-bar .checkbox-label { flex-direction: row; align-items: center; gap: 6px; }

    .queue-table { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); overflow-x: auto; }
    .queue-row {
        display: grid;
        grid-template-columns: 1.2fr 1fr 0.7fr 0.7fr 0.9fr 0.9fr 0.9fr 0.8fr 0.8fr 0.9fr 0.9fr 0.9fr 0.9fr 0.9fr 0.5fr 0.9fr 0.7fr;
        gap: 12px;
        padding: 10px 16px;
        border-top: 1px solid var(--border);
        font-size: 13px;
        align-items: center;
    }
    .queue-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .queue-row.clickable { cursor: pointer; }
    .queue-row.clickable:hover { background: var(--surface-subtle); }
    .queue-name { font-family: monospace; }
    .gap { color: var(--border-strong); }
    .zero-consumers { color: var(--error-700); font-weight: bold; }

    .badge { display: inline-block; padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: 500; background: var(--success-50); color: var(--success-700); width: fit-content; }
    .badge.degraded { background: var(--warning-50); color: var(--warning-700); }

    .status { padding: 16px; text-align: center; color: var(--text-secondary); }
    .status.error { color: var(--error-700); }

    .queue-detail { padding: 16px 24px; background: var(--surface-subtle); border-top: 1px solid var(--border); font-size: 13px; }
    .detail-actions { margin-bottom: 12px; }
    .detail-actions button { padding: 6px 12px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; }
    .gap-note { margin-top: 12px; font-size: 11px; color: var(--text-muted); }
</style>
