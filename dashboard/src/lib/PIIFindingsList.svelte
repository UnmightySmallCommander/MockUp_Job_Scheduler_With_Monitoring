<script lang="ts">
    import { startRefresh } from "./refresh";
    import { piiRefreshTick } from "./liveRefreshStores";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { latestOnly, isAbort } from "./latestOnly";
    import { getPIIFindings, type PIIFindingItem, type PIIListResponse } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import { detectorVersionText } from "./policyView";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { currentPath, parsePath, updateParams } from "../lib/router";

    let findings: PIIFindingItem[] = [];
    let page: PIIListResponse["page"] | null = null;
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let isFetching = false;

    let piiTypeFilter = "";
    let sourceFilter = "";
    let policyActionFilter = "";
    let runIdFilter = "";
    let detectorIdFilter = "";

    let ready = false;
    let unsubscribePath: (() => void) | undefined;
    
    function syncFiltersFromUrl() {
        const { params } = parsePath($currentPath);
        piiTypeFilter = params.get("pii_type") ?? "";
        sourceFilter = params.get("source") ?? "";
        policyActionFilter = params.get("policy_action") ?? "";
        runIdFilter = params.get("run_id") ?? "";
        detectorIdFilter = params.get("detector_id") ?? "";
    }
    
    function commitFilters() {
        updateParams({
            pii_type: piiTypeFilter,
            source: sourceFilter,
            policy_action: policyActionFilter,
            run_id: runIdFilter,
            detector_id: detectorIdFilter,
        });
    }

    const latest = latestOnly();
    let loadingMore = false;

    function findingsParams(offset: number): string {
        const params = new URLSearchParams();
        if (piiTypeFilter) params.set("pii_type", piiTypeFilter);
        if (sourceFilter) params.set("source", sourceFilter);
        if (policyActionFilter) params.set("policy_action", policyActionFilter);
        if (runIdFilter) params.set("run_id", runIdFilter);
        if (detectorIdFilter) params.set("detector_id", detectorIdFilter);
        params.set("limit", "50");
        params.set("offset", String(offset));
        return `?${params.toString()}`;
    }

    // Batch 7 (RFC-009 §20): the next 50, appended. Uses the same latest-only guard, so a filter change while it is in flight wins.
    async function loadMore() {
        if (loadingMore || !page?.has_more) return;
        loadingMore = true;
        const req = latest.start();
        try {
            const res = await getPIIFindings(findingsParams(findings.length), req.signal);
            if (!req.isCurrent()) return;
            findings = [...findings, ...res.piis];
            page = res.page;
        } catch (e) {
            if (!isAbort(e) && req.isCurrent()) error = e;
        } finally {
            loadingMore = false;
        }
    }

    async function loadFindings() {
        const req = latest.start();
        isFetching = true;
        commitFilters();
        try {
            const res = await getPIIFindings(findingsParams(0), req.signal);
            if (!req.isCurrent()) return;
            findings = res.piis;
            page = res.page;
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
                loadFindings(); 
            }
        });
    
        ready = true;
        loadFindings();
    
        stopRefresh = startRefresh(loadFindings, { ticks: [piiRefreshTick], gaugeEveryMs: 30000 });
    });

   onDestroy(() => {
        unsubscribePath?.();
        stopRefresh?.();
    });

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isFetching, error, isEmpty: findings.length === 0 });
</script>

<div class="filter-bar">
    <label>PII type:<input type="text" bind:value={piiTypeFilter} on:change={loadFindings} placeholder="e.g. SSN" /></label>
    <label>Source:<input type="text" bind:value={sourceFilter} on:change={loadFindings} placeholder="e.g. JOB_PAYLOAD" /></label>
    <label>
        Policy action:
        <select bind:value={policyActionFilter} on:change={loadFindings}>
            <option value="">All</option>
            <option value="REDACT">REDACT</option>
            <option value="MASK">MASK</option>
            <option value="OBSERVE">OBSERVE</option>
            <option value="BLOCK">BLOCK</option>
        </select>
    </label>
    <label>Run ID:<input type="text" bind:value={runIdFilter} on:change={loadFindings} placeholder="exact job id" /></label>
    <label>Detector:<input type="text" bind:value={detectorIdFilter} on:change={loadFindings} placeholder="e.g. builtin-ssn" /></label>
    <button on:click={loadFindings}>Refresh</button>
</div>

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} />
    <p class="count-line">{findings.length} of {page?.total ?? findings.length} findings</p>

    <div class="pii-table">
        <div class="pii-row header">
            <span>Type</span>
            <span>Source</span>
            <span>Field Path</span>
            <span>Confidence</span>
            <span>Policy Action</span>
            <span>Run</span>
            <span>Attempt</span>
            <span>Detector / Version</span>
            <span>Policy Name / Version</span>
            <span>Rule ID</span>
            <span>Mask Strategy</span>
            <span>Time</span>
        </div>

         {#each findings as f, i (i)}
            <div class="pii-row">
                <span>{f.type}</span>
                <span>{f.source}</span>
                <span>{f.field_path || "—"}</span>
                <span>{(f.confidence * 100).toFixed(0)}%</span>
                <span class="badge" class:redact={f.policy_action === "REDACT"} class:mask={f.policy_action === "MASK"} class:block={f.policy_action === "BLOCK"}>{f.policy_action}</span>
                <span class="run-id">{f.run_id.slice(0, 8)}…</span>
                <span class="gap" title="not available -- always empty for pre-execution scans, no Attempt exists yet at detection time">n/a (no attempt yet)</span>
                <span>{f.detector_id} <span class:gap={!f.detector_version} title="the version of the detector that made this finding, from the policy">({detectorVersionText(f.detector_version)})</span></span>
                <span>{f.policy_name} v{f.policy_version}</span>
                <span>{f.rule_id}</span>
                <span>{f.mask_strategy || "n/a"}</span>
                <span>{new Date(f.detected_at).toLocaleString()}</span>
            </div>
        {/each}
    </div>
    {#if page?.has_more}
        <button class="load-more" on:click={loadMore} disabled={loadingMore}>{loadingMore ? "Loading…" : "Load more"}</button>
    {/if}

    <p class="gap-summary">
        "Attempt" is empty for findings from pre-execution scanning -- no
        Attempt exists yet at that point. "(no version)" means the policy gave
        that detector no version.
    </p>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .filter-bar { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; padding: 16px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-xs); margin-bottom: 16px; }
    .filter-bar label { display: flex; flex-direction: column; font-size: 12px; font-weight: 500; color: var(--text-secondary); gap: 5px; }
    .filter-bar input, .filter-bar select { padding: 6px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); }
    .filter-bar button { padding: 6px 12px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; }

    .count-line { font-size: 12px; color: var(--text-muted); margin: 8px 0 0; }

    .pii-table { margin-top: 8px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); overflow-x: auto; }
    .pii-row {
        display: grid;
        grid-template-columns: 0.8fr 1fr 1fr 0.8fr 1fr 0.8fr 0.8fr 1.2fr 1.2fr 0.8fr 1fr 1fr;
        gap: 12px;
        padding: 10px 16px;
        border-top: 1px solid var(--border);
        font-size: 13px;
        align-items: center;
    }
    .pii-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .gap { color: var(--border-strong); cursor: help; }

    .badge { display: inline-block; padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: 500; background: var(--surface-muted); color: var(--text-secondary); width: fit-content; }
    .badge.redact { background: var(--error-50); color: var(--error-700); }
    .badge.mask { background: var(--warning-50); color: var(--warning-700); }
    .badge.block { background: var(--pink-50); color: var(--pink-700); }

    .gap-summary { margin-top: 16px; padding: 12px; background: var(--surface-subtle); border-radius: var(--radius-sm); font-size: 12px; color: var(--text-muted); }

    .run-id { font-family: monospace; font-size: 12px; }
</style>