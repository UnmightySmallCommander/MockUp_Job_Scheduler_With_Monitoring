<script lang="ts">
    import { scanStatusLabel, SCAN_STATUS_FILTERS } from "./policyView";
    import { definitionLabel, metadataEntries, triggerLabel } from "./runIdentity";
    import { formatLimitSeconds, stageBadgeClass, stageBadgeLabel, timeoutProgressPercent } from "./runLimits";
    import { activateOnKey } from "./a11y";
    import Interpretation from "./Interpretation.svelte";
    import { startRefresh } from "./refresh";
    import { runRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled, timeRange, globalSearchQuery, activeFilterCount } from "../lib/stores";
    import { latestOnly, isAbort } from "./latestOnly";
    import { rangeStart } from "./timeRange";
    import { getRuns, getRunDetail, cancelRun, type RunListItem, type RunDetailResponse } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import { statusOf, statusClass, statusLabel, statusDisagrees } from "../lib/status";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { currentPath, parsePath, updateParams } from "../lib/router";
    import JsonTree from "../lib/JsonTree.svelte";
    import TimelineView from "../lib/TimelineView.svelte";
    import RunArtifactsPanel from "../lib/RunArtifactsPanel.svelte";
    import ChainSummaryPanel from "../lib/ChainSummaryPanel.svelte";
    import { retryStageLabel, retryStageHint, canCancel, cancelConfirmText } from "./runLifecycleView";

    let rows: RunListItem[] = [];
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let ready = false;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    let jobTypeFilter = "";
    let executionStateFilter = "";
    let queueFilter = "";

    let showAdvanced = false;
    let workerFilter = "";
    let scheduleIdFilter = "";
    let monitoringAnnotationFilter = "";
    let attemptCountFilter = "";
    let failureCategoryFilter = "";
    let piiTypeFilter = "";
    let piiScanStatusFilter = "";
    let alertTypeFilter = "";
    let alertSeverityFilter = "";
    let durationFromFilter = "";
    let durationToFilter = "";

    let unsubscribePath: (() => void) | undefined;

    let expandedRunId: string | null = null;
    let runDetail: RunDetailResponse | null = null;
    let chainSiblings: RunListItem[] = [];
    let detailLoading = false;
    let detailError: string | null = null;

    let timelineChainId: string | null = null;

    function syncFiltersFromUrl() {
        const { params } = parsePath($currentPath);
        jobTypeFilter = params.get("job_type") ?? "";
        executionStateFilter = params.get("execution_state") ?? "";
        queueFilter = params.get("queue") ?? "";
        workerFilter = params.get("worker_id") ?? "";
        scheduleIdFilter = params.get("schedule_id") ?? "";
        monitoringAnnotationFilter = params.get("monitoring_annotation") ?? "";
        attemptCountFilter = params.get("attempt_count") ?? "";
        failureCategoryFilter = params.get("failure_category") ?? "";
        piiTypeFilter = params.get("pii_type") ?? "";
        piiScanStatusFilter = params.get("pii_scan_status") ?? "";
        alertTypeFilter = params.get("alert_type") ?? "";
        alertSeverityFilter = params.get("alert_severity") ?? "";
        durationFromFilter = params.get("duration_from") ?? "";
        durationToFilter = params.get("duration_to") ?? "";
    }

    function commitFilters() {
        updateParams({
            job_type: jobTypeFilter,
            execution_state: executionStateFilter,
            queue: queueFilter,
            worker_id: workerFilter,
            schedule_id: scheduleIdFilter,
            monitoring_annotation: monitoringAnnotationFilter,
            attempt_count: attemptCountFilter,
            failure_category: failureCategoryFilter,
            pii_type: piiTypeFilter,
            pii_scan_status: piiScanStatusFilter,
            alert_type: alertTypeFilter,
            alert_severity: alertSeverityFilter,
            duration_from: durationFromFilter,
            duration_to: durationToFilter,
        });
    }

    // The lower bound for the selected range, or null for "all" (no lower bound). The window
    // lengths live in lib/timeRange.ts so this screen, RunCards and the charts cannot drift apart.
    function getTimeRangeStart(): Date | null {
        return rangeStart($timeRange);
    }

    const latest = latestOnly();

    async function loadRuns() {
        const req = latest.start();
        isFetching = true;
        commitFilters();

        try {
            const params = new URLSearchParams();
            const rangeStart = getTimeRangeStart();
            if (rangeStart) params.set("created_from", rangeStart.toISOString());

            if (jobTypeFilter) params.set("job_type", jobTypeFilter);
            if (executionStateFilter) params.set("execution_state", executionStateFilter);
            if (queueFilter) params.set("queue", queueFilter);
            if (workerFilter) params.set("worker_id", workerFilter);
            if (scheduleIdFilter) params.set("schedule_id", scheduleIdFilter);
            if (monitoringAnnotationFilter) params.set("monitoring_annotation", monitoringAnnotationFilter);
            if (attemptCountFilter) params.set("attempt_count", attemptCountFilter);
            if (failureCategoryFilter) params.set("failure_category", failureCategoryFilter);
            if (piiTypeFilter) params.set("pii_type", piiTypeFilter);
            if (piiScanStatusFilter) params.set("pii_scan_status", piiScanStatusFilter);
            if (alertTypeFilter) params.set("alert_type", alertTypeFilter);
            if (alertSeverityFilter) params.set("alert_severity", alertSeverityFilter);
            if (durationFromFilter) params.set("duration_from", durationFromFilter);
            if (durationToFilter) params.set("duration_to", durationToFilter);
            if ($globalSearchQuery) params.set("run_id", $globalSearchQuery);

            params.set("limit", "25");

            const res = await getRuns(`?${params.toString()}`, req.signal);
            if (!req.isCurrent()) return; // a newer search has started; this answer is stale
            rows = res.runs;
            error = null;
        } catch (e) {
            if (isAbort(e) || !req.isCurrent()) return;
            error = e;
        } finally {
            if (req.isCurrent()) {
                isFetching = false;
                hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
            }
        }
    }

    onMount(() => {
        syncFiltersFromUrl();

        unsubscribePath = currentPath.subscribe(() => {
            if (ready) {
                syncFiltersFromUrl();
                loadRuns();
            }
        });

        ready = true;
        loadRuns();

        stopRefresh = startRefresh(loadRuns, { ticks: [runRefreshTick], gaugeEveryMs: 30000 });
    });

    onDestroy(() => {
        unsubscribePath?.();
        stopRefresh?.();
    });

    $: if (ready && $timeRange) {
        loadRuns();
    }

    $: activeFilterCount.set(
        [
            jobTypeFilter, executionStateFilter, queueFilter, workerFilter, scheduleIdFilter,
            monitoringAnnotationFilter, attemptCountFilter, failureCategoryFilter, piiTypeFilter,
            piiScanStatusFilter, alertTypeFilter, alertSeverityFilter, durationFromFilter, durationToFilter,
        ].filter(Boolean).length
    );

    function clearAllFilters() {
        jobTypeFilter = ""; executionStateFilter = ""; queueFilter = ""; workerFilter = "";
        scheduleIdFilter = ""; monitoringAnnotationFilter = ""; attemptCountFilter = "";
        failureCategoryFilter = ""; piiTypeFilter = ""; piiScanStatusFilter = "";
        alertTypeFilter = ""; alertSeverityFilter = ""; durationFromFilter = ""; durationToFilter = "";
        loadRuns();
    }

    $: state = deriveState({
        hasLoadedOnce,
        hasLoadedSuccessfully,
        isFetching,
        error,
        isEmpty: rows.length === 0,
    });

    function formatDuration(ns: number): string {
        if (!ns) return "—";
        const seconds = ns / 1_000_000_000;
        if (seconds < 60) return `${seconds.toFixed(1)}s`;
        return `${Math.floor(seconds / 60)}m ${Math.round(seconds % 60)}s`;
    }

    function shortId(id: string): string {
        if (!id) return "—";
        return id.length > 12 ? `${id.slice(0, 8)}…` : id;
    }

    // MouseEvent | KeyboardEvent: this same handler fires from both a click
    // and an Enter/Space keydown, so it must accept either.
    async function copyId(id: string, e: MouseEvent | KeyboardEvent) {
        e.stopPropagation(); // do not also toggle the row this span sits inside
        await navigator.clipboard.writeText(id);
    }

    function monitoringHealth(row: RunListItem): "OK" | "Attention" {
        const unresolved = (row.annotations ?? []).some(a => a.ResolvedAt === null);
        return unresolved ? "Attention" : "OK";
    }

    function piiStatusLabel(row: RunListItem): string {
        return scanStatusLabel(row.ScanStatus, row.pii_findings?.length ?? 0);
    }

    function isFreshEventTime(iso: string | undefined): boolean {
        if (!iso) return false;
        return new Date(iso).getFullYear() > 1970;
    }

    function latestKnownTransition(run: RunListItem): { label: string; time: Date } | null {
        const candidates = [
            { label: "Run completed", iso: run.completed_at },
            { label: "Run started", iso: run.started_at },
            { label: "Run queued", iso: run.queued_at },
        ];
        const real = candidates
            .filter(c => isFreshEventTime(c.iso))
            .map(c => ({ label: c.label, time: new Date(c.iso) }));
        if (real.length === 0) return null;
        return real.reduce((latest, c) => (c.time > latest.time ? c : latest));
    }

    let cancelError: string | null = null;

    async function doCancel(row: RunListItem) {
        cancelError = null;
        if (!window.confirm(cancelConfirmText(row.JobId))) return;
        try {
            await cancelRun(row.JobId);
            expandedRunId = null; // collapse, then reload the list so the row shows its new state
            await loadRuns();
        } catch (e) {
            cancelError = e instanceof Error ? e.message : "Could not cancel the run.";
        }
    }

    async function toggleExpanded(row: RunListItem) {
        if (expandedRunId === row.JobId) {
            expandedRunId = null;
            return;
        }

        expandedRunId = row.JobId;
        detailLoading = true;
        detailError = null;
        runDetail = null;
        chainSiblings = [];

        try {
            const [detail, chainRes] = await Promise.all([
                getRunDetail(row.JobId),
                getRuns(`?execution_chain_id=${row.ExecutionChainId}&limit=50&offset=0`),
            ]);

            runDetail = detail;
            chainSiblings = chainRes.runs.sort((a, b) => a.RetryIndex - b.RetryIndex);
        } catch (e) {
            detailError = errorMessage(e);
        } finally {
            detailLoading = false;
        }
    }

    function findSibling(row: RunListItem, direction: "prev" | "next"): RunListItem | undefined {
        const idx = chainSiblings.findIndex(s => s.JobId === row.JobId);
        if (idx === -1) return undefined;
        return direction === "prev" ? chainSiblings[idx - 1] : chainSiblings[idx + 1];
    }
</script>

<div class="filter-bar">
    <label>Job type:<input type="text" bind:value={jobTypeFilter} on:change={loadRuns} placeholder="e.g. CUSTOMER_UPDATE" /></label>
    <label>
        Execution state:
        <select bind:value={executionStateFilter} on:change={loadRuns}>
            <option value="">All</option>
            <option value="Pending">Pending</option>
            <option value="Queued">Queued</option>
            <option value="Running">Running</option>
            <option value="Completed">Completed</option>
            <option value="Failed">Failed</option>
            <option value="Blocked">Blocked</option>
            <option value="Cancelled">Cancelled</option>
        </select>
    </label>
    <label>Queue:<input type="text" bind:value={queueFilter} on:change={loadRuns} placeholder="e.g. tasks:stream" /></label>

    <button on:click={() => showAdvanced = !showAdvanced}>
        {showAdvanced ? "Hide" : "Show"} advanced filters
    </button>
    <button on:click={loadRuns}>Refresh</button>

    {#if $activeFilterCount > 0}
        <button class="clear-btn" on:click={clearAllFilters}>Clear {$activeFilterCount} filter{$activeFilterCount > 1 ? "s" : ""}</button>
    {/if}
</div>

{#if showAdvanced}
    <div class="filter-bar advanced">
        <label>Worker:<input type="text" bind:value={workerFilter} on:change={loadRuns} placeholder="e.g. Consumer-a" /></label>
        <label>Schedule ID:<input type="text" bind:value={scheduleIdFilter} on:change={loadRuns} /></label>
        <label>Monitoring annotation:<input type="text" bind:value={monitoringAnnotationFilter} on:change={loadRuns} placeholder="e.g. RUN_LOST" /></label>
        <label>Attempt count:<input type="number" bind:value={attemptCountFilter} on:change={loadRuns} /></label>
        <label>Failure category:<input type="text" bind:value={failureCategoryFilter} on:change={loadRuns} /></label>
        <label>PII type:<input type="text" bind:value={piiTypeFilter} on:change={loadRuns} placeholder="e.g. SSN" /></label>
        <label>
            PII scan status:
            <select bind:value={piiScanStatusFilter} on:change={loadRuns}>
                {#each SCAN_STATUS_FILTERS as opt (opt.value)}
                    <option value={opt.value}>{opt.label}</option>
                {/each}
            </select>
        </label>
        <label>Alert type:<input type="text" bind:value={alertTypeFilter} on:change={loadRuns} placeholder="e.g. RUN_STUCK" /></label>
        <label>
            Alert severity:
            <select bind:value={alertSeverityFilter} on:change={loadRuns}>
                <option value="">All</option>
                <option value="INFO">INFO</option>
                <option value="WARNING">WARNING</option>
                <option value="CRITICAL">CRITICAL</option>
            </select>
        </label>
        <label>Duration from (s):<input type="number" bind:value={durationFromFilter} on:change={loadRuns} /></label>
        <label>Duration to (s):<input type="number" bind:value={durationToFilter} on:change={loadRuns} /></label>
    </div>
{/if}

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <div class="run-table">
        <div class="run-row header">
            <span>Run ID</span><span>Retry</span><span>Job Type</span><span>Queue</span><span>State</span>
            <span>Monitoring</span><span>Attempts</span><span>Worker</span><span>Created</span>
            <span>Duration</span><span>PII</span><span>Alerts</span>
        </div>

        {#each rows as row (row.JobId)}
            <div class="run-row clickable" on:click={() => toggleExpanded(row)} role="button" tabindex="0" on:keydown={(e) => activateOnKey(e, () => toggleExpanded(row))}>
                <span class="run-id-cell">
                    <span
                        class="copyable"
                        title={row.JobId}
                        role="button"
                        tabindex="0"
                        on:click={(e) => copyId(row.JobId, e)}
                        on:keydown={(e) => {
                            if (e.key === "Enter" || e.key === " ") {
                                e.preventDefault();
                                copyId(row.JobId, e);
                            }
                        }}
                    >{shortId(row.JobId)}</span>
                    {#if row.RetryIndex > 0}
                        <span class="retry-indicator">↳ retry of {shortId(row.ParentRunId)}</span>
                    {/if}
                    {#if retryStageLabel(row.retry_stage)}
                        <span class="stage-chip" title={retryStageHint(row.retry_stage)}>{retryStageLabel(row.retry_stage)}</span>
                    {/if}
                </span>
                <span>{row.RetryIndex}</span>
                <span>{row.TaskType}</span>
                <span>{row.Queue || "—"}</span>
                <span class="badge {statusClass(statusOf(row))}" title={statusDisagrees(row) ? `The run projection says "${row.current_status}"; this is the task's own status.` : ""}>
                    {statusLabel(statusOf(row))}{#if statusDisagrees(row)} ⚠{/if}
                </span>
                <span class="badge" class:attention={monitoringHealth(row) === "Attention"}>{monitoringHealth(row)}</span>
                <span>{row.AttemptCount}</span>
                <span>{row.LatestWorker || "—"}</span>
                <span>{new Date(row.CreatedAt).toLocaleString()}</span>
                <span>{formatDuration(row.Duration)}{#if stageBadgeLabel(row.limits)}
                    <span class="limit-badge {stageBadgeClass(row.limits)}" title="Past a limit set for this job type (monitoring only: the run is not stopped)">{stageBadgeLabel(row.limits)}</span>{/if}</span>
                <span>{piiStatusLabel(row)}</span>
                <span>{row.active_alert_count}</span>
            </div>

            {#if expandedRunId === row.JobId}
                <div class="run-detail">
                    <div class="detail-header">
                        <div class="id-row"><span class="id-label">Execution Chain:</span><span class="id-value">{row.ExecutionChainId}</span></div>
                        <div class="id-row"><span class="id-label">Parent Run:</span><span class="id-value">{row.ParentRunId || "— (origin run)"}</span></div>
                        <div class="id-row"><span class="id-label">Retry Index:</span><span class="id-value">{row.RetryIndex}</span></div>

                        {#if !detailLoading}
                            {@const prev = findSibling(row, "prev")}
                            {@const next = findSibling(row, "next")}
                            <div class="retry-links">
                                {#if prev}<button on:click|stopPropagation={() => toggleExpanded(prev)}>← Previous retry ({prev.JobId.slice(0, 8)}…)</button>{/if}
                                {#if next}<button on:click|stopPropagation={() => toggleExpanded(next)}>Next retry ({next.JobId.slice(0, 8)}…) →</button>{/if}
                            </div>
                        {/if}
                    </div>

                    {#if detailLoading}
                        <p class="loading">Loading run detail...</p>
                    {:else if detailError}
                        <p class="detail-error">{detailError}</p>
                    {:else if runDetail}
                        {@const transition = latestKnownTransition(runDetail.run)}
                        {@const traceId = runDetail.run.TraceID ?? ""}
                        <div class="first-viewport">
                            <div class="viewport-item"><span class="viewport-label">Execution state</span>
                                <span class="badge {statusClass(statusOf(runDetail.run))}">{statusLabel(statusOf(runDetail.run))}</span>
                            </div>
                            <div class="viewport-item"><span class="viewport-label">Abnormal condition?</span>
                                <span class="badge" class:attention={monitoringHealth(runDetail.run) === "Attention"}>{monitoringHealth(runDetail.run)}</span>
                            </div>
                            <div class="viewport-item"><span class="viewport-label">Latest event</span>
                                <span>{#if transition}{transition.label} — {transition.time.toLocaleString()}{:else}No state transition recorded{/if}</span>
                            </div>
                            <div class="viewport-item"><span class="viewport-label">State age</span>
                                <span>{#if transition}{Math.round((Date.now() - transition.time.getTime()) / 1000)}s ago{:else}Unknown{/if}</span>
                            </div>
                            <div class="viewport-item"><span class="viewport-label">Data freshness</span>
                                <span>{#if runDetail.freshness?.last_updated_at}{runDetail.freshness.lag_seconds.toFixed(1)}s old{:else}Unknown <small>(backend gap)</small>{/if}</span>
                            </div>
                            <div class="viewport-item"><span class="viewport-label">Payload size</span>
                                <span>{runDetail.payload_size_bytes.toLocaleString()} bytes</span>
                            </div>
                        </div>

                        <ChainSummaryPanel runId={row.JobId} stamp={runDetail.run.Status} />

                        {#if canCancel(runDetail.run.Status)}
                            <div class="detail-section">
                                <button on:click|stopPropagation={() => doCancel(row)}>Cancel this run</button>
                                <span class="cancel-note">Only possible before a worker starts it.</span>
                                {#if cancelError}<p class="detail-error">{cancelError}</p>{/if}
                            </div>
                        {/if}

                        {#if runDetail.run.contradicted}
                            <p class="contradiction">⚠ Contradictory signals: {runDetail.run.contradiction_note || "two different final states were recorded"}. The first one is kept.</p>
                        {/if}
                        {#if statusDisagrees(runDetail.run)}
                            <p class="contradiction">⚠ The run projection says "{runDetail.run.current_status}" but the task is {runDetail.run.Status}. Run <code>go run ./cmd/rebuildprojections</code> to repair the projection.</p>
                        {/if}

                        <div class="detail-section correlation">
                            <h4>Correlation</h4>
                            <dl>
                                <dt>Trace id</dt>
                                <dd>{#if traceId}<span class="copyable" role="button" tabindex="0" title="Click to copy" on:click={(e) => copyId(traceId, e)} on:keydown={(e) => (e.key === "Enter" || e.key === " ") && copyId(traceId, e)}>{traceId}</span>{:else}—{/if}</dd>
                                <dt>Execution chain</dt>
                                <dd>{runDetail.run.ExecutionChainId ? shortId(runDetail.run.ExecutionChainId) : "—"}</dd>
                                <dt>Trigger</dt>
                                <dd>{triggerLabel(runDetail.run.trigger_type)}</dd>
                                <dt>Job definition</dt>
                                <dd>{definitionLabel(runDetail.run.job_definition_id)}</dd>
                                {#if metadataEntries(runDetail.run.metadata).length > 0}
                                    <dt>Metadata</dt>
                                    <dd>{#each metadataEntries(runDetail.run.metadata) as [key, value] (key)}<span class="meta-pair"><code>{key}</code>={value}</span>{/each}</dd>
                                {/if}
                                <dt>Schedule occurrence</dt>
                                <dd>{runDetail.run.ScheduleOccurrenceId || "—"}</dd>
                                <dt>RFC state</dt>
                                <dd>{runDetail.run.rfc_state || "—"}{#if runDetail.run.rfc_state}<Interpretation basis="the RFC name for the stored status and the newest attempt's failure category" />{/if}</dd>
                                <dt>Published to Redis</dt>
                                <dd>{#if runDetail.run.PublishedAt}{new Date(runDetail.run.PublishedAt).toLocaleString()}{:else}—{/if}</dd>
                                <dt>Attempts</dt>
                                <dd>{runDetail.run.attempt_count ?? runDetail.run.AttemptCount} · latest worker {runDetail.run.latest_worker_id || runDetail.run.LatestWorker || "—"}</dd>
                                <dt>Open alerts / annotations</dt>
                                <dd>{runDetail.run.open_alert_count ?? runDetail.run.active_alert_count ?? 0} / {runDetail.run.active_annotation_count ?? runDetail.run.annotations?.length ?? 0}</dd>
                            </dl>
                        </div>

                        {#if runDetail.run.limits}
                            {@const limits = runDetail.run.limits}
                            {@const progress = timeoutProgressPercent(limits)}
                            <div class="detail-section limits">
                                <h4>Limits for this job type <Interpretation basis="set per job type in the monitoring rules; monitoring only, nothing stops the run" /></h4>
                                <dl>
                                    <dt>Expected duration</dt><dd>{formatLimitSeconds(limits.expected_duration_seconds)}</dd>
                                    <dt>Warning after</dt><dd>{formatLimitSeconds(limits.warning_after_seconds)}</dd>
                                    <dt>Timeout</dt><dd>{formatLimitSeconds(limits.timeout_seconds)}</dd>
                                    {#if limits.has_run_override}<dt>Limits from</dt><dd>this run's own execution config (beats the job type's)</dd>{/if}
                                    <dt>Ran for</dt>
                                    <dd>{limits.elapsed_seconds === null ? "not started" : formatLimitSeconds(limits.elapsed_seconds)}
                                        {#if stageBadgeLabel(limits)}<span class="limit-badge {stageBadgeClass(limits)}">{stageBadgeLabel(limits)}</span>{/if}
                                        {#if progress !== null}<span class="limit-progress" title="{progress}% of the timeout"><span style="width: {progress}%"></span></span>{/if}
                                    </dd>
                                </dl>
                            </div>
                        {/if}

                        <hr />

                        <div class="detail-section">
                            <h4>Attempts ({runDetail.run.attempts?.length ?? 0})</h4>
                            <JsonTree value={runDetail.run.attempts ?? []} />
                        </div>
                        <div class="detail-section">
                            <h4>PII Findings ({runDetail.run.pii_findings?.length ?? 0})</h4>
                            <JsonTree value={runDetail.run.pii_findings ?? []} />
                        </div>
                        <div class="detail-section">
                            <h4>Annotations ({runDetail.run.annotations?.length ?? 0})</h4>
                            <JsonTree value={runDetail.run.annotations ?? []} />
                        </div>

                        <RunArtifactsPanel runId={row.JobId} />

                        <div class="detail-section">
                            <button on:click|stopPropagation={() => timelineChainId = row.ExecutionChainId}>View full timeline →</button>
                        </div>

                        <details>
                            <summary>Debug JSON (full response)</summary>
                            <pre>{JSON.stringify(runDetail, null, 2)}</pre>
                        </details>
                    {/if}
                </div>
            {/if}
        {/each}
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

{#if timelineChainId}
    <TimelineView chainId={timelineChainId} onClose={() => timelineChainId = null} />
{/if}

<style>
    .filter-bar { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; padding: 16px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-xs); }
    .filter-bar.advanced { border-top: 1px solid var(--border); margin-top: -1px; border-top-left-radius: 0; border-top-right-radius: 0; }
    .filter-bar:not(.advanced):has(+ .advanced) { border-bottom-left-radius: 0; border-bottom-right-radius: 0; }
    .filter-bar label { display: flex; flex-direction: column; font-size: 12px; font-weight: 500; color: var(--text-secondary); gap: 5px; }
    .filter-bar input, .filter-bar select { padding: 6px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); }
    .filter-bar button { padding: 6px 12px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; }
    .clear-btn { background: var(--error-50); border-color: var(--error-700); color: var(--error-700); }

    .run-table { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); overflow-x: auto; }
    /* CREATED holds a full locale timestamp, so it gets the widest share; without it the date wraps mid-value and the rows go ragged. */
    .run-row { display: grid; grid-template-columns: 1fr 0.5fr 1.1fr 0.9fr 0.9fr 0.8fr 0.6fr 0.9fr 1.8fr 0.7fr 1.1fr 0.6fr; gap: 12px; padding: 12px 16px; border-top: 1px solid var(--border); font-size: 13px; align-items: center; }
    .run-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .run-row.clickable { cursor: pointer; }
    .run-row.clickable:hover { background: var(--surface-subtle); }

    .run-id-cell { display: flex; flex-direction: column; gap: 2px; }
    .retry-indicator { font-size: 11px; color: var(--text-muted); }
    .copyable { cursor: pointer; text-decoration: underline dotted; font-family: monospace; width: fit-content; }

    .badge { display: inline-block; padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: 500; background: var(--surface-muted); color: var(--text-secondary); width: fit-content; }
    .badge.failed { background: var(--error-50); color: var(--error-700); }
    .badge.running { background: var(--info-50); color: var(--info-700); }
    .badge.pending { background: var(--surface-muted); color: var(--text-secondary); }
    .badge.queued { background: var(--info-50); color: var(--info-700); }
    .badge.completed { background: var(--success-50); color: var(--success-700); }
    .badge.blocked { background: var(--pink-50); color: var(--pink-700); }
    .badge.cancelled { background: var(--surface-muted); color: var(--text-secondary); text-decoration: line-through; }
    .stage-chip { font-size: 11px; padding: 1px 6px; border-radius: var(--radius-sm); background: var(--warning-50); color: var(--warning-700); margin-left: 4px; white-space: nowrap; width: fit-content; }
    .cancel-note { font-size: 12px; color: var(--text-secondary); }
    .contradiction { margin: 8px 0; padding: 8px 12px; background: var(--warning-50); color: var(--warning-700); border-radius: var(--radius-sm); font-size: 12px; }
    .meta-pair { display: inline-block; margin-right: 10px; }
    .limits dl { display: grid; grid-template-columns: max-content 1fr; gap: 4px 16px; margin: 0; font-size: 12px; }
    .limit-badge { display: inline-block; margin-left: 6px; padding: 1px 6px; border-radius: var(--radius); font-size: 11px; }
    .limit-warn { background: var(--warning-50); color: var(--warning-700); }
    .limit-bad { background: var(--error-50); color: var(--error-700); }
    .limit-progress { display: inline-block; width: 80px; height: 6px; margin-left: 8px; background: var(--border); border-radius: 3px; vertical-align: middle; overflow: hidden; }
    .limit-progress > span { display: block; height: 100%; background: var(--error-600); }
    .correlation dl { display: grid; grid-template-columns: max-content 1fr; gap: 4px 16px; margin: 0; font-size: 12px; }
    .correlation dt { color: var(--text-muted); }
    .correlation dd { margin: 0; }
    .badge.attention { background: var(--warning-50); color: var(--warning-700); }

    .run-detail { padding: 16px 24px; background: var(--surface-subtle); border-top: 1px solid var(--border); font-size: 13px; }
    .detail-header { margin-bottom: 16px; }
    .id-row { display: flex; gap: 8px; margin-bottom: 4px; }
    .id-label { color: var(--text-secondary); min-width: 130px; }
    .id-value { font-family: monospace; }
    .retry-links { display: flex; gap: 8px; margin-top: 8px; }
    .retry-links button { padding: 4px 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; font-size: 12px; }

    .first-viewport { display: grid; grid-template-columns: repeat(3, 1fr); gap: 16px; margin-bottom: 8px; }
    .viewport-item { display: flex; flex-direction: column; gap: 4px; }
    .viewport-label { font-size: 11px; color: var(--text-muted); }

    .detail-section { margin-top: 16px; }
    .detail-section h4 { font-size: 13px; margin-bottom: 8px; }
    .loading, .detail-error { padding: 12px 0; color: var(--text-secondary); }
</style>
