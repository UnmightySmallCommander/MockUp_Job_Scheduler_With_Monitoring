<script lang="ts">
    import SortControl from "./SortControl.svelte";
    import { parseSort, sortBy } from "./sortView";
    import { activateOnKey } from "./a11y";
    import { startRefresh } from "./refresh";
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { getSchedules, getScheduleDetail, type ScheduleDefinition, type ScheduleDetailResponse } from "../lib/api";
    import { deriveState, errorMessage } from "../lib/dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import JsonTree from "../lib/JsonTree.svelte";
    import AffectedRunsView from "../lib/AffectedRunsView.svelte";
    import { currentPath, parsePath, updateParams } from "../lib/router";
    import { scheduleRefreshTick } from "../lib/liveRefreshStores";
    import { formatLateness, outcomeClass, outcomeLabel, countOutcomes, distributionLabel, skippedLabel } from "../lib/scheduleView";

    let schedules: ScheduleDefinition[] = [];
    let details: Record<string, ScheduleDetailResponse> = {};
    let error: unknown = null;
    let stopRefresh: (() => void) | undefined;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let partialNote: string | null = null;
    let detailFailures: string[] = [];
    $: partialNote = detailFailures.length > 0 ? `drift and occurrence details for ${detailFailures.length} schedule(s)` : null;
    let isFetching = false;

    let expandedSchedule: string | null = null;
    let affectedRunsSchedule: string | null = null;

    let unsubscribePath: (() => void) | undefined;
 
    function syncFiltersFromUrl() {
        const { params } = parsePath($currentPath);
        scheduleIdFilter = params.get("schedule_id") ?? "";
        enabledFilter = (params.get("enabled") as typeof enabledFilter) ?? "";
    }

    function commitFilters() {
        updateParams({
            schedule_id: scheduleIdFilter,
            enabled: enabledFilter,
        });
    }

    async function backfillDetail(scheduleId: string) {
        try {
            details[scheduleId] = await getScheduleDetail(scheduleId);
            details = details; // trigger reactivity, plain object mutation isn't tracked
        } catch {
            // leave unset -- row shows "…" and the page says it is partial
            if (!detailFailures.includes(scheduleId)) detailFailures = [...detailFailures, scheduleId];
        }
    }

    async function loadSchedules() {
        isFetching = true;
        try {
            const res = await getSchedules();
            schedules = res.schedules;
            detailFailures = [];
            error = null;

            for (const s of schedules) {
                backfillDetail(s.ScheduleId);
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
            syncFiltersFromUrl();
        });
    
        loadSchedules();
        stopRefresh = startRefresh(loadSchedules, { gaugeEveryMs: 30000 });
    });
    
    onDestroy(() => {
        unsubscribePath?.();
        stopRefresh?.();
    });

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isPartial: partialNote !== null,  isFetching, error, isEmpty: schedules.length === 0 });

    function nextExpected(s: ScheduleDefinition): string {
        const d = details[s.ScheduleId];
        const iso = d?.next_expected_at ?? s.NextRunAt;
        if (!iso) return "—";
        return new Date(iso).toLocaleString();
    }

    // RFC-010 §22: this page now has its own live connection (Schedules.svelte), so a schedule event reloads the list instead of
    // waiting for the 10 second poll.
    let lastScheduleTick = 0;
    $: if ($scheduleRefreshTick !== lastScheduleTick) {
        lastScheduleTick = $scheduleRefreshTick;
        if (lastScheduleTick > 0) loadSchedules();
    }

    function missedDelayedCount(scheduleId: string): number {
        const annotations = details[scheduleId]?.annotations ?? [];
        return annotations.filter(a => a.Type.includes("MISSED") || a.Type.includes("DELAYED")).length;
    }

    function latestDrift(scheduleId: string): { creation: number | null; start: number | null } {
        const runs = details[scheduleId]?.recent_runs ?? [];
        if (runs.length === 0) return { creation: null, start: null };
        const latest = runs[0];
        return { creation: latest.creation_drift_seconds, start: latest.start_drift_seconds };
    }

    function toggleExpanded(scheduleId: string) {
        expandedSchedule = expandedSchedule === scheduleId ? null : scheduleId;
    }

    let scheduleIdFilter = "";
    let enabledFilter: "" | "enabled" | "disabled" = "";

    // Batch 7: ?sort= (client-side).
    const SCHEDULE_SORTS = [
        { key: "id", label: "Schedule" }, { key: "enabled", label: "Enabled" }, { key: "next", label: "Next expected" },
    ];
    $: scheduleSort = parseSort(parsePath($currentPath).params.get("sort"), SCHEDULE_SORTS.map((o) => o.key));
    $: sortedSchedules = sortBy(visibleSchedules, scheduleSort, {
        id: (s) => s.ScheduleId, enabled: (s) => (s.Enabled ? 1 : 0), next: (s) => new Date(s.NextRunAt).getTime(),
    });

    $: visibleSchedules = schedules.filter(s => {
        if (scheduleIdFilter && !s.ScheduleId.toLowerCase().includes(scheduleIdFilter.toLowerCase())) return false;
        if (enabledFilter === "enabled" && !s.Enabled) return false;
        if (enabledFilter === "disabled" && s.Enabled) return false;
        return true;
    });
</script>

<div class="filter-bar">
    <label>
        Schedule ID:
        <input type="text" bind:value={scheduleIdFilter} placeholder="e.g. TEST-SCHED" on:change={commitFilters} />
    </label>
    <label>
        Status:
        <select bind:value={enabledFilter} on:change={commitFilters}>
            <option value="">All</option>
            <option value="enabled">Enabled</option>
            <option value="disabled">Disabled</option>
        </select>
    </label>
</div>

<div class="filter-bar"><SortControl options={SCHEDULE_SORTS} /></div>

<div class="schedule-table">
    <div class="schedule-row header">
        <span>Schedule</span>
        <span>Enabled</span>
        <span>Next Expected</span>
        <span>Recent Occurrences</span>
        <span>Creation Drift</span>
        <span>Start Drift</span>
        <span>Missed/Delayed</span>
        <span>Skipped</span>
        <span>Result Distribution</span>
        <span>Associated Runs</span>
    </div>

    {#if showsData(state)}
        <DataStateNote {state} message={errorMessage(error)} {partialNote} />
        {#each sortedSchedules as s (s.ScheduleId)}
            {@const drift = latestDrift(s.ScheduleId)}
            <div class="schedule-row clickable" on:click={() => toggleExpanded(s.ScheduleId)} role="button" tabindex="0" on:keydown={(e) => activateOnKey(e, () => toggleExpanded(s.ScheduleId))}>
                <span class="schedule-id">{s.ScheduleId}</span>
                <span class="badge" class:enabled={s.Enabled}>{s.Enabled ? "Enabled" : "Disabled"}</span>
                <span>{nextExpected(s)}</span>
                <span>{details[s.ScheduleId]?.recent_runs.length ?? "…"}</span>
                <span>{drift.creation !== null ? `${drift.creation.toFixed(0)}s` : "…"}</span>
                <span>{drift.start !== null ? `${drift.start.toFixed(0)}s` : (details[s.ScheduleId] ? "n/a" : "…")}</span>
                <span>{details[s.ScheduleId] ? missedDelayedCount(s.ScheduleId) : "…"}</span>
                <span class:skipped-some={(details[s.ScheduleId]?.projection?.occurrences_skipped ?? 0) > 0} title="Occurrences the scheduler passed over without creating a run">{details[s.ScheduleId] ? skippedLabel(details[s.ScheduleId].projection?.occurrences_skipped) : "…"}</span>
                <span class="distribution">{distributionLabel(s.run_summary)}</span>
                <span>
                    <button on:click|stopPropagation={() => affectedRunsSchedule = s.ScheduleId}>View →</button>
                </span>
            </div>

            {#if expandedSchedule === s.ScheduleId}
                <div class="schedule-detail">
                    {#if details[s.ScheduleId]}
                        {@const ledger = details[s.ScheduleId].occurrences ?? []}
                        {@const outcomes = countOutcomes(ledger)}
                        <h4>Occurrences ({ledger.length}) — {outcomes.created} created, {outcomes.skipped} skipped{outcomes.due > 0 ? `, ${outcomes.due} due with no run recorded` : ""}</h4>
                        {#if ledger.length === 0}
                            <p class="status">No occurrences recorded yet. Occurrences are recorded as the schedule fires; run <code>go run ./cmd/rebuildprojections</code> to backfill earlier runs.</p>
                        {:else}
                            <div class="occurrence-table">
                                <div class="occurrence-row header">
                                    <span>Expected</span><span>Outcome</span><span>Run</span><span>Creation late by</span><span>Execution began late by</span>
                                </div>
                                {#each ledger as o (o.occurrence_id)}
                                    <div class="occurrence-row">
                                        <span>{new Date(o.expected_at).toLocaleString()}</span>
                                        <span class="outcome {outcomeClass(o.outcome)}">{outcomeLabel(o.outcome)}</span>
                                        <span class="run-ref" title={o.run_id}>{o.run_id ? o.run_id.slice(-8) : "—"}</span>
                                        <span>{formatLateness(o.creation_lateness_seconds)}</span>
                                        <span>{formatLateness(o.start_lateness_seconds)}</span>
                                    </div>
                                {/each}
                            </div>
                        {/if}

                        <h4>Recent Runs ({details[s.ScheduleId].recent_runs.length})</h4>
                        <JsonTree value={details[s.ScheduleId].recent_runs} />

                        <h4>Annotations ({details[s.ScheduleId].annotations.length})</h4>
                        <JsonTree value={details[s.ScheduleId].annotations} />
                    {:else}
                        <p class="status">Loading detail...</p>
                    {/if}
                </div>
            {/if}
        {/each}
    {:else}
        <DataStateBanner {state} message={errorMessage(error)} />
    {/if}
</div>

{#if affectedRunsSchedule}
    <AffectedRunsView scheduleId={affectedRunsSchedule} onClose={() => affectedRunsSchedule = null} />
{/if}

<style>
    .schedule-table { margin-top: 12px; border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); overflow-x: auto; }
    .schedule-row {
        display: grid;
        grid-template-columns: 1.2fr 0.8fr 1.3fr 1fr 1fr 1fr 1fr 1fr 1.3fr 0.8fr;
        gap: 12px;
        padding: 10px 16px;
        border-top: 1px solid var(--border);
        font-size: 13px;
        align-items: center;
    }
    .schedule-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .schedule-row.clickable { cursor: pointer; }
    .schedule-row.clickable:hover { background: var(--surface-subtle); }
    .schedule-id { font-family: monospace; }
    .distribution { font-size: 12px; }

    .badge { display: inline-block; padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: 500; background: var(--error-50); color: var(--error-700); width: fit-content; }
    .badge.enabled { background: var(--success-50); color: var(--success-700); }

    .status { padding: 16px; text-align: center; color: var(--text-secondary); }

    .schedule-detail { padding: 16px 24px; background: var(--surface-subtle); border-top: 1px solid var(--border); font-size: 13px; }
    .schedule-detail h4 { font-size: 13px; margin: 12px 0 8px; }

    .skipped-some { color: var(--warning-700); font-weight: bold; }
    .occurrence-table { border: 1px solid var(--border); border-radius: var(--radius-lg); background: var(--surface); box-shadow: var(--shadow-xs); background: var(--surface); overflow-x: auto; margin-bottom: 8px; }
    .occurrence-row { display: grid; grid-template-columns: 1.4fr 1.3fr 0.8fr 1fr 1.2fr; gap: 12px; padding: 6px 12px; border-top: 1px solid var(--border); font-size: 12px; align-items: center; }
    .occurrence-row.header { font-weight: 600; font-size: 11px; letter-spacing: 0.04em; text-transform: uppercase; color: var(--text-muted); background: var(--gray-50); border-top: none; }
    .run-ref { font-family: monospace; }
    .outcome { display: inline-block; padding: 1px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: bold; width: fit-content; background: var(--border); }
    .outcome.created { background: var(--success-50); color: var(--success-700); }
    .outcome.skipped { background: var(--warning-50); color: var(--warning-700); }
    .outcome.due { background: var(--error-50); color: var(--error-700); }

    .schedule-row button { padding: 4px 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; font-size: 12px; }

    .filter-bar { display: flex; gap: 16px; align-items: flex-end; flex-wrap: wrap; padding: 16px; background: var(--surface); border: 1px solid var(--border); border-radius: var(--radius-lg); box-shadow: var(--shadow-xs); margin-bottom: 16px; }
    .filter-bar label { display: flex; flex-direction: column; font-size: 12px; font-weight: 500; color: var(--text-secondary); gap: 5px; }
    .filter-bar input, .filter-bar select { padding: 6px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); }
</style>