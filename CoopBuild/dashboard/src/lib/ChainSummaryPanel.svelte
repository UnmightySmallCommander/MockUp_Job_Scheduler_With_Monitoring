<script lang="ts">
    import { onMount } from "svelte";
    import { getRunSummary, type ChainSummary } from "./api";
    import { findingsLabel, previousFailuresLabel, retryStageHint, retryStageLabel, summaryDuration } from "./runLifecycleView";

    export let runId: string;
    // Changes when the run's state changes, so the summary is fetched again.
    export let stamp: string | undefined = undefined;

    let summary: ChainSummary | null = null;
    let error: string | null = null;
    let loading = true;

    async function load(id: string) {
        try {
            summary = (await getRunSummary(id)).summary;
            error = null;
        } catch (e) {
            error = e instanceof Error ? e.message : "Could not load the summary.";
        } finally {
            loading = false;
        }
    }

    onMount(() => load(runId));
    $: if (!loading && stamp !== undefined) load(runId);
</script>

<div class="detail-section" data-testid="chain-summary">
    <h4>Summary (whole chain)</h4>
    {#if loading}
        <p class="muted">Loading…</p>
    {:else if error}
        <p class="muted">{error}</p>
    {:else if summary}
        <dl class="kv">
            <dt>Status</dt><dd>{summary.status}</dd>
            <dt>Attempts</dt><dd>{summary.attempts} across {summary.runs} {summary.runs === 1 ? "run" : "runs"}</dd>
            <dt>Duration</dt><dd>{summaryDuration(summary.total_duration_seconds)} total</dd>
            <dt>Execution</dt><dd>{summaryDuration(summary.final_attempt_duration_seconds)} final attempt</dd>
            <dt>Workers</dt><dd>{summary.workers.length ? summary.workers.join(", ") : "—"}</dd>
            <dt>PII</dt><dd>{findingsLabel(summary.pii_findings)}</dd>
            <dt>Failures</dt><dd>{previousFailuresLabel(summary.previous_failures)}</dd>
        </dl>
        {#if summary.stages.some((s) => s.retry_stage !== "")}
            <div class="stages">
                {#each summary.stages as st (st.run_id)}
                    {#if st.retry_stage !== ""}
                        <span class="stage-chip" title={retryStageHint(st.retry_stage)}>run {st.retry_index}: {retryStageLabel(st.retry_stage)}</span>
                    {/if}
                {/each}
            </div>
        {/if}
    {/if}
</div>

<style>
    .muted { color: var(--text-secondary); font-size: 12px; margin: 4px 0; }
    .kv { display: grid; grid-template-columns: max-content 1fr; gap: 2px 12px; margin: 4px 0; }
    .kv dt { color: var(--text-secondary); font-size: 12px; }
    .kv dd { margin: 0; }
    .stages { display: flex; flex-wrap: wrap; gap: 4px; margin-top: 4px; }
    .stage-chip { font-size: 11px; padding: 1px 6px; border-radius: var(--radius); background: var(--warning-50); color: var(--warning-700); }
</style>
