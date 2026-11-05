<script lang="ts">
    import { onMount } from "svelte";
    import { getRunArtifacts, type RunArtifact } from "./api";
    import { bodyNote, findingsText, groupByAttempt, sourceLabel, truncatedNote } from "./artifactView";

    export let runId: string;

    let artifacts: RunArtifact[] = [];
    let loading = true;
    let error: string | null = null;

    onMount(async () => {
        try {
            artifacts = (await getRunArtifacts(runId)).artifacts ?? [];
        } catch (e) {
            error = e instanceof Error ? e.message : "Could not load the logs.";
        } finally {
            loading = false;
        }
    });

    $: groups = groupByAttempt(artifacts);
</script>

<div class="detail-section" data-testid="sanitized-logs">
    <h4>Sanitized Logs ({artifacts.length})</h4>
    {#if loading}
        <p class="muted">Loading…</p>
    {:else if error}
        <p class="muted">{error}</p>
    {:else if artifacts.length === 0}
        <p class="muted">Nothing was stored for this run yet. Results, errors and logs appear here after a worker finishes it.</p>
    {:else}
        {#each groups as group (group.attemptId)}
            <div class="attempt-group">
                <div class="attempt-title">Attempt <code>{group.attemptId}</code></div>
                {#each group.items as a (a.artifact_id)}
                    <div class="artifact">
                        <div class="artifact-head">
                            <strong>{sourceLabel(a.source)}</strong>
                            <span class="chip">{a.scan_status || "NOT_SCANNED"}</span>
                            <span class="muted">{findingsText(a.finding_count)}</span>
                        </div>
                        {#if bodyNote(a)}
                            <p class="muted">{bodyNote(a)}</p>
                        {:else}
                            <pre>{a.sanitized_body}</pre>
                        {/if}
                        {#if truncatedNote(a)}<p class="muted">{truncatedNote(a)}</p>{/if}
                    </div>
                {/each}
            </div>
        {/each}
    {/if}
</div>

<style>
    .muted { color: var(--text-secondary); font-size: 12px; margin: 4px 0; }
    .attempt-group { margin: 8px 0; }
    .attempt-title { font-size: 12px; color: var(--text); }
    .artifact { border: 1px solid var(--border); border-radius: var(--radius-sm); padding: 6px 8px; margin: 6px 0; }
    .artifact-head { display: flex; gap: 8px; align-items: center; }
    .chip { font-size: 11px; padding: 1px 6px; border-radius: var(--radius); background: var(--info-50); }
    pre { white-space: pre-wrap; word-break: break-word; max-height: 240px; overflow: auto; margin: 4px 0; background: var(--surface-subtle); padding: 6px; }
</style>
