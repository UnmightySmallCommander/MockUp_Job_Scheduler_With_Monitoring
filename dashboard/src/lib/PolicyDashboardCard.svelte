<script lang="ts">
    import { onMount } from "svelte";
    import { getPolicyHistory, getPolicyRules, getPolicyDetectors, getActivePolicy, getPolicyRevisions, rollbackPolicy, type PolicyDrift, type PolicyRevisionItem } from "./api";
    import { driftMessage, detectorVersionText, triggerLabel, rollbackPrompt, shortChecksum } from "./policyView";
    import { deriveState, errorMessage } from "./dataState";
    import { showsData } from "./pageState";
    import DataStateNote from "./DataStateNote.svelte";
    import DataStateBanner from "./DataStateBanner.svelte";

    // RFC-006 §31 Dashboard Requirements. Covers the 3 items that had no
    // view at all: policy revision history, safe rule summaries, and the
    // detector inventory. The other 4 (active policy version/status,
    // finding counts by rule/action/type, scanner policy-version drift) are
    // already shown by GetActivePolicy, PIIHealthCards, and the Monitoring
    // Health page's scanner_drift field respectively.

    import type { PolicyActivationItem, PolicyRuleSummary, PolicyDetectorSummary } from "./api";

    let history: PolicyActivationItem[] = [];
    let drift: PolicyDrift | null = null;
    $: drift_note = driftMessage(drift);
    let rules: PolicyRuleSummary[] = [];
    let detectors: PolicyDetectorSummary[] = [];
    let revisions: PolicyRevisionItem[] = [];
    let rollbackError: string | null = null;
    let rollingBack = false;
    let error: unknown = null;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let partialNote: string | null = null;
    let driftUnavailable = false;
    $: partialNote = driftUnavailable ? "the check that the policy file still matches the active policy failed" : null;
    let isFetching = false;

    onMount(() => load());

    async function load() {
        isFetching = true;
        try {
            const [h, r, d] = await Promise.all([getPolicyHistory(), getPolicyRules(), getPolicyDetectors()]);
            history = h.activations ?? [];
            rules = r.rules ?? [];
            detectors = d.detectors ?? [];

            // PRD 5: the revisions a rollback can go to. Best-effort: an older backend has none, and the card works without them.
            try {
                revisions = (await getPolicyRevisions()).revisions ?? [];
            } catch {
                revisions = [];
            }

            // RFC-006 §32: is the file on disk still the policy that is active? Best-effort: an older backend has no `drift`.
            try {
                drift = (await getActivePolicy()).drift ?? null;
                driftUnavailable = false;
            } catch {
                drift = null;
                driftUnavailable = true;
            }
            error = null;
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
            if (!error) hasLoadedSuccessfully = true;
        }
    }

    async function doRollback(rev: PolicyRevisionItem) {
        if (rollingBack || !window.confirm(rollbackPrompt(rev))) return;
        rollingBack = true;
        rollbackError = null;
        try {
            await rollbackPolicy(rev.checksum);
            await load();
        } catch (e) {
            rollbackError = errorMessage(e); // the server's reason: not allowed, already active, or the revision no longer validates
        } finally {
            rollingBack = false;
        }
    }

    $: state = deriveState({ hasLoadedOnce, hasLoadedSuccessfully, isPartial: partialNote !== null,  isFetching, error, isEmpty: history.length === 0 && rules.length === 0 && detectors.length === 0 });
</script>

<h4>PII Policy</h4>

{#if drift_note}
    <p class="drift-note {drift_note.kind}">⚠ {drift_note.text}</p>
{/if}

{#if showsData(state)}
    <DataStateNote {state} message={errorMessage(error)} {partialNote} />
    <div class="grid">
        <div class="card">
            <span>Revision History</span>
            <table>
                <thead><tr><th>Version</th><th>How</th><th>Result</th><th>When</th></tr></thead>
                <tbody>
                    {#each history as a (a.ActivatedAt + a.PolicyVersion)}
                        <tr>
                            <td>{a.PolicyVersion}</td>
                            <td class:rollback={a.Trigger === "ROLLBACK"}>{triggerLabel(a.Trigger)}</td>
                            <td class:bad={a.Result !== "SUCCESS"}>{a.Result}{a.FailureReason ? `: ${a.FailureReason}` : ""}</td>
                            <td>{new Date(a.ActivatedAt).toLocaleString()}</td>
                        </tr>
                    {/each}
                </tbody>
            </table>
        </div>

        <div class="card">
            <span>Stored Revisions ({revisions.length})</span>
            {#if rollbackError}<p class="rollback-error">{rollbackError}</p>{/if}
            <ul>
                {#each revisions as rev (rev.checksum)}
                    <li>
                        {rev.name} v{rev.version} <code>{shortChecksum(rev.checksum)}</code>
                        {#if rev.active}<strong>active</strong>
                        {:else}<button type="button" disabled={rollingBack} on:click={() => doRollback(rev)}>Roll back</button>{/if}
                    </li>
                {/each}
            </ul>
        </div>

        <div class="card">
            <span>Detector Inventory ({detectors.length})</span>
            <ul>
                {#each detectors as d (d.id)}
                    <li class:disabled={!d.enabled}>{d.id} — {d.pii_type} ({d.type}, {detectorVersionText(d.version)}){!d.enabled ? " [disabled]" : ""}</li>
                {/each}
            </ul>
        </div>

        <div class="card">
            <span>Active Rules ({rules.length})</span>
            <ul>
                {#each rules as r (r.id)}
                    <li>{r.id} — {(r.pii_types ?? []).join(", ") || "any"} → {r.action_type}{r.mask_strategy ? ` (${r.mask_strategy})` : ""}</li>
                {/each}
            </ul>
        </div>
    </div>
{:else}
    <DataStateBanner {state} message={errorMessage(error)} />
{/if}

<style>
    .drift-note { margin: 0 0 12px; padding: 8px 12px; border-radius: var(--radius-sm); font-size: 12px; background: var(--warning-50); color: var(--warning-700); }
    .drift-note.unreadable { background: var(--surface-muted); color: var(--text-secondary); }
    h4 { font-size: 13px; margin: 20px 0 8px; color: var(--text-secondary); }
    .grid { display: grid; grid-template-columns: repeat(2, 1fr); gap: 16px; }
    .card { border: 1px solid var(--border); border-radius: var(--radius); padding: 12px; background: var(--surface); box-shadow: var(--shadow-xs); }
    .card span { font-size: 11px; color: var(--text-secondary); display: block; margin-bottom: 6px; }
    table { width: 100%; font-size: 11px; border-collapse: collapse; }
    th, td { text-align: left; padding: 2px 4px; }
    .bad { color: var(--error-700); }
    .rollback { color: var(--warning-700); font-weight: 600; }
    .rollback-error { color: var(--error-700); font-size: 11px; margin: 0 0 6px; }
    ul { list-style: none; margin: 0; padding: 0; font-size: 11px; }
    li { padding: 2px 0; }
    li.disabled { color: var(--text-muted); text-decoration: line-through; }
</style>