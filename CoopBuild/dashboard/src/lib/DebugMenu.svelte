<script lang="ts">
    import {
        createTask,
        createDebugSchedule,
        createDebugAlert,
        deleteDebugRun,
        deleteDebugSchedule,
        deleteDebugAlert,
        toggleSchedule,
        getSchedules,
        getAlerts,
        listDemoScenarios,
        runDemoScenario,
        ApiError,
        type ScheduleDefinition,
        type Alert,
        type DemoScenario,
        type DemoScenarioResult,
    } from "./api";
    import { debugMenuEnabled } from "./debugConfig";
    import Icon from "./Icon.svelte";

    let open = false;
    let tab: "demo" | "task" | "schedule" | "alert" | "manage" = "demo";
    let busy = false;
    let result: string | null = null;
    let errorMsg: string | null = null;

    // --- Demo scenarios (one button each) ---
    let scenarios: DemoScenario[] = [];
    let scenariosLoaded = false;
    let scenariosLoading = false;
    let runningId: string | null = null;
    let lastRun: DemoScenarioResult | null = null;

    // Groups in the order they are demoed, not alphabetically: the job's own path first, then what is done to its data, then
    // what watches it. "Not from a button" is last because those are the ones that need a terminal.
    const groupOrder = ["Job execution", "Personal data", "Scheduling", "Monitoring", "Alerts", "Live updates", "Not from a button"];

    $: groupedScenarios = groupOrder
        .map((name) => ({ name, items: scenarios.filter((s) => s.group === name) }))
        .filter((g) => g.items.length > 0);

    // --- New Task (real pipeline: POST /tasks) ---
    let taskName = "";
    let taskType = "";
    let taskPayload = "{}";
    let taskQueue = "";

    // --- New Schedule (debug-only insert) ---
    let schedTaskName = "";
    let schedTaskType = "";
    let schedPayload = "{}";
    let schedIntervalSeconds = 60;
    let schedEnabled = true;
    let schedNextRunAt = ""; // datetime-local string; blank = due now

    // --- New Alert (debug-only insert) ---
    let alertType = "RUN_STUCK";
    let alertSeverity = "WARNING";
    let alertSubjectType = "RUN";
    let alertSubjectId = "";
    let alertSummary = "";
    let alertEvidence = "";

    // --- Manage ---
    let schedules: ScheduleDefinition[] = [];
    let alerts: Alert[] = [];
    let manageLoading = false;
    let deleteRunId = "";
    let alsoDeleteRuns = true;

    function resetMessages() {
        result = null;
        errorMsg = null;
    }

    function selectTab(next: typeof tab) {
        tab = next;
        resetMessages();
        if (next === "manage") loadManage();
        if (next === "demo" && !scenariosLoaded) loadScenarios();
    }

    async function loadScenarios() {
        scenariosLoading = true;
        try {
            const res = await listDemoScenarios();
            scenarios = res.scenarios ?? [];
            scenariosLoaded = true;
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            scenariosLoading = false;
        }
    }

    async function onRunScenario(scenario: DemoScenario) {
        resetMessages();
        lastRun = null;
        runningId = scenario.id;
        try {
            lastRun = await runDemoScenario(scenario.id);
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            runningId = null;
        }
    }

    // The panel opens on the demo tab, so the list has to load the first time it is opened as well.
    $: if (open && tab === "demo" && !scenariosLoaded && !scenariosLoading) loadScenarios();

    function describeError(e: unknown): string {
        if (e instanceof ApiError) {
            // 403/404 here almost always means the debug flag/scope isn't on for this backend, not a bad form.
            if (e.status === 403) return `${e.message} (is "debug.write" granted on this backend?)`;
            if (e.status === 404 && tab !== "manage") {
                return 'This backend has no debug endpoints registered (ENABLE_DEBUG_ENDPOINTS is not "true").';
            }
            return e.message;
        }
        return "Request failed.";
    }

    async function loadManage() {
        manageLoading = true;
        try {
            const [s, a] = await Promise.all([getSchedules("?limit=25"), getAlerts("?limit=25")]);
            schedules = s.schedules ?? [];
            alerts = a.alerts ?? [];
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            manageLoading = false;
        }
    }

    function shortId(id: string): string {
        return id && id.length > 14 ? `${id.slice(0, 11)}…` : id || "—";
    }

    async function submitTask() {
        resetMessages();
        busy = true;
        try {
            const res = await createTask({
                TaskName: taskName,
                TaskType: taskType,
                Payload: taskPayload,
                ...(taskQueue ? { Queue: taskQueue } : {}),
            });
            result = `Created task ${res.JobId} (${res.Status})`;
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            busy = false;
        }
    }

    async function submitSchedule() {
        resetMessages();
        busy = true;
        try {
            const res = await createDebugSchedule({
                task_name: schedTaskName,
                task_type: schedTaskType,
                payload: schedPayload,
                interval_seconds: Number(schedIntervalSeconds),
                enabled: schedEnabled,
                ...(schedNextRunAt ? { next_run_at: new Date(schedNextRunAt).toISOString() } : {}),
            });
            result = `Created schedule ${res.ScheduleId}`;
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            busy = false;
        }
    }

    async function submitAlert() {
        resetMessages();
        busy = true;
        try {
            const res = await createDebugAlert({
                alert_type: alertType,
                severity: alertSeverity,
                subject_type: alertSubjectType,
                subject_id: alertSubjectId,
                summary: alertSummary,
                ...(alertEvidence ? { evidence: alertEvidence } : {}),
            });
            result = `Created alert ${res.AlertID}`;
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            busy = false;
        }
    }

    async function onToggleSchedule(s: ScheduleDefinition) {
        resetMessages();
        const next = !s.Enabled;
        try {
            await toggleSchedule(s.ScheduleId, next);
            // optimistic local update, so the switch does not wait on a full reload
            schedules = schedules.map(x => (x.ScheduleId === s.ScheduleId ? { ...x, Enabled: next } : x));
            result = `Schedule ${shortId(s.ScheduleId)} ${next ? "enabled" : "disabled"}`;
        } catch (e) {
            errorMsg = describeError(e);
        }
    }

    async function onDeleteSchedule(s: ScheduleDefinition) {
        const extra = alsoDeleteRuns ? " and every run it created" : "";
        if (!window.confirm(`Delete schedule ${shortId(s.ScheduleId)}${extra}? This cannot be undone.`)) return;
        resetMessages();
        try {
            const res = await deleteDebugSchedule(s.ScheduleId, alsoDeleteRuns);
            schedules = schedules.filter(x => x.ScheduleId !== s.ScheduleId);
            result = `Deleted schedule${res.deleted_runs ? ` and ${res.deleted_runs} run(s)` : ""}`;
        } catch (e) {
            errorMsg = describeError(e);
        }
    }

    async function onDeleteAlert(a: Alert) {
        if (!window.confirm(`Delete alert ${shortId(a.alert_id)}? This cannot be undone.`)) return;
        resetMessages();
        try {
            await deleteDebugAlert(a.alert_id);
            alerts = alerts.filter(x => x.alert_id !== a.alert_id);
            result = "Alert deleted";
        } catch (e) {
            errorMsg = describeError(e);
        }
    }

    async function onDeleteRun() {
        if (!deleteRunId.trim()) return;
        if (!window.confirm(`Delete run ${deleteRunId}? This cannot be undone.`)) return;
        resetMessages();
        busy = true;
        try {
            await deleteDebugRun(deleteRunId.trim());
            result = `Deleted run ${deleteRunId.trim()}`;
            deleteRunId = "";
        } catch (e) {
            errorMsg = describeError(e);
        } finally {
            busy = false;
        }
    }
</script>

{#if debugMenuEnabled}
    <button class="debug-toggle" on:click={() => (open = !open)}>
        {#if open}<Icon name="x" size={15} />Close{:else}<Icon name="plus" size={15} />Debug{/if}
    </button>

    {#if open}
        <div class="debug-panel">
            <header class="panel-head">
                <h4>Debug menu</h4>
                <p>Demo and testing only. Needs ENABLE_DEBUG_ENDPOINTS=true.</p>
            </header>

            <div class="debug-tabs">
                <button class:active={tab === "demo"} on:click={() => selectTab("demo")}>Demo</button>
                <button class:active={tab === "task"} on:click={() => selectTab("task")}>Task</button>
                <button class:active={tab === "schedule"} on:click={() => selectTab("schedule")}>Schedule</button>
                <button class:active={tab === "alert"} on:click={() => selectTab("alert")}>Alert</button>
                <button class:active={tab === "manage"} on:click={() => selectTab("manage")}>Manage</button>
            </div>

            {#if tab === "demo"}
                <div class="demo">
                    {#if scenariosLoading && scenarios.length === 0}
                        <p class="empty">Loading scenarios\u2026</p>
                    {:else if scenarios.length === 0}
                        <p class="empty">No scenarios. Is ENABLE_DEBUG_ENDPOINTS set to true on this backend?</p>
                    {/if}

                    {#each groupedScenarios as group (group.name)}
                        <div class="section-head" class:first={group.name === groupedScenarios[0].name}>
                            <h5>{group.name}</h5>
                        </div>

                        {#each group.items as scenario (scenario.id)}
                            <div class="scenario" class:unavailable={!scenario.available}>
                                <span class="scenario-title">{scenario.title}</span>
                                {#if scenario.available}
                                    <button
                                        class="run-btn"
                                        on:click={() => onRunScenario(scenario)}
                                        disabled={runningId !== null}
                                    >{runningId === scenario.id ? "Running\u2026" : "Run"}</button>
                                {:else}
                                    <span class="pill manual-pill">Manual</span>
                                {/if}
                            </div>
                        {/each}
                    {/each}

                    {#if lastRun}
                        <div class="ran">
                            <p class="ran-title">{lastRun.title}</p>
                            {#if lastRun.created && lastRun.created.length > 0}
                                <ul class="rows">
                                    {#each lastRun.created as item (item.id)}
                                        <li>
                                            <span class="row-id" title={item.id}>{shortId(item.id)}</span>
                                            <span class="row-sub">{item.kind}</span>
                                        </li>
                                    {/each}
                                </ul>
                            {/if}
                            {#if lastRun.report}
                                <p class="ran-report">
                                    examined {lastRun.report.examined} &middot; missing {lastRun.report.missing} &middot; wrong {lastRun.report.wrong} &middot; junk {lastRun.report.junk}
                                </p>
                            {/if}
                        </div>
                    {/if}
                </div>
            {:else if tab === "task"}
                <form on:submit|preventDefault={submitTask}>
                    <label>Task name<input bind:value={taskName} required /></label>
                    <label>Task type<input bind:value={taskType} required placeholder="e.g. CUSTOMER_UPDATE" /></label>
                    <label>Payload (JSON)<textarea bind:value={taskPayload} rows="3"></textarea></label>
                    <label>Queue (optional)<input bind:value={taskQueue} placeholder="blank = default queue" /></label>
                    <p class="hint">Real pipeline: PII scan, execution chain, publish to Redis.</p>
                    <button class="primary" type="submit" disabled={busy}>{busy ? "Creating…" : "Create task"}</button>
                </form>
            {:else if tab === "schedule"}
                <form on:submit|preventDefault={submitSchedule}>
                    <label>Task name<input bind:value={schedTaskName} required /></label>
                    <label>Task type<input bind:value={schedTaskType} required /></label>
                    <label>Payload (JSON)<textarea bind:value={schedPayload} rows="3"></textarea></label>
                    <label>Interval (seconds)<input type="number" bind:value={schedIntervalSeconds} min="1" required /></label>
                    <label>Next run at (optional)<input type="datetime-local" bind:value={schedNextRunAt} /></label>
                    <label class="checkbox"><input type="checkbox" bind:checked={schedEnabled} /> Enabled</label>
                    <p class="hint">Direct DB insert — no production endpoint creates a schedule today.</p>
                    <button class="primary" type="submit" disabled={busy}>{busy ? "Creating…" : "Create schedule"}</button>
                </form>
            {:else if tab === "alert"}
                <form on:submit|preventDefault={submitAlert}>
                    <label>Alert type<input bind:value={alertType} required placeholder="e.g. RUN_STUCK" /></label>
                    <label>
                        Severity
                        <select bind:value={alertSeverity}>
                            <option value="INFO">INFO</option>
                            <option value="WARNING">WARNING</option>
                            <option value="CRITICAL">CRITICAL</option>
                        </select>
                    </label>
                    <label>Subject type<input bind:value={alertSubjectType} required placeholder="e.g. RUN" /></label>
                    <label>Subject ID<input bind:value={alertSubjectId} required /></label>
                    <label>Summary<input bind:value={alertSummary} required /></label>
                    <label>Evidence (optional JSON)<textarea bind:value={alertEvidence} rows="2"></textarea></label>
                    <p class="hint">Fabricated end-state row — skips rule matching, so it is never auto-resolved.</p>
                    <button class="primary" type="submit" disabled={busy}>{busy ? "Creating…" : "Create alert"}</button>
                </form>
            {:else}
                <div class="manage">
                    <div class="section-head first">
                        <h5>Schedules</h5>
                        <button class="link" on:click={loadManage} disabled={manageLoading}>
                            {manageLoading ? "Loading…" : "Refresh"}
                        </button>
                    </div>

                    <label class="checkbox tight">
                        <input type="checkbox" bind:checked={alsoDeleteRuns} />
                        Also delete the runs a schedule created
                    </label>

                    {#if schedules.length === 0}
                        <p class="empty">{manageLoading ? "Loading…" : "No schedules."}</p>
                    {:else}
                        <ul class="rows">
                            {#each schedules as s (s.ScheduleId)}
                                <li>
                                    <span class="row-id" title={s.ScheduleId}>{shortId(s.ScheduleId)}</span>
                                    <span class="row-sub">{s.TaskType || s.TaskName || ""}{s.IntervalSeconds ? ` · ${s.IntervalSeconds}s` : ""}</span>
                                    <span class="pill" class:on={s.Enabled}>{s.Enabled ? "On" : "Off"}</span>
                                    <button
                                        class="switch"
                                        class:on={s.Enabled}
                                        role="switch"
                                        aria-checked={s.Enabled}
                                        aria-label="Turn schedule {s.Enabled ? 'off' : 'on'}"
                                        title={s.Enabled ? "Turn off" : "Turn on"}
                                        on:click={() => onToggleSchedule(s)}
                                    ><span class="knob"></span></button>
                                    <button class="icon-btn danger" title="Delete schedule" aria-label="Delete schedule" on:click={() => onDeleteSchedule(s)}>
                                        <Icon name="trash" size={14} />
                                    </button>
                                </li>
                            {/each}
                        </ul>
                    {/if}

                    <div class="section-head">
                        <h5>Alerts</h5>
                    </div>

                    {#if alerts.length === 0}
                        <p class="empty">{manageLoading ? "Loading…" : "No alerts."}</p>
                    {:else}
                        <ul class="rows">
                            {#each alerts as a (a.alert_id)}
                                <li>
                                    <span class="row-id" title={a.alert_id}>{shortId(a.alert_id)}</span>
                                    <span class="row-sub">{a.alert_type}</span>
                                    <span class="pill sev {a.severity.toLowerCase()}">{a.severity}</span>
                                    <button class="icon-btn danger" title="Delete alert" aria-label="Delete alert" on:click={() => onDeleteAlert(a)}>
                                        <Icon name="trash" size={14} />
                                    </button>
                                </li>
                            {/each}
                        </ul>
                    {/if}

                    <div class="section-head">
                        <h5>Delete a run</h5>
                    </div>
                    <div class="inline-form">
                        <input bind:value={deleteRunId} placeholder="run id (ULID)" />
                        <button class="danger-btn" on:click={onDeleteRun} disabled={busy || !deleteRunId.trim()}>Delete</button>
                    </div>
                    <p class="hint">Deletes the run row only; its attempts and events stay behind, unreachable.</p>
                </div>
            {/if}

            {#if result}<p class="result ok">{result}</p>{/if}
            {#if errorMsg}<p class="result err">{errorMsg}</p>{/if}
        </div>
    {/if}
{/if}

<style>
    .debug-toggle {
        position: fixed;
        bottom: 20px;
        right: 20px;
        z-index: 1000;
        display: flex;
        align-items: center;
        gap: 7px;
        padding: 10px 16px;
        border-radius: var(--radius-pill);
        border: 1px solid var(--gray-800);
        background: var(--gray-900);
        color: var(--text-inverse);
        cursor: pointer;
        font-size: 13px;
        font-weight: 500;
        box-shadow: var(--shadow-lg);
        transition: background 0.15s ease;
    }
    .debug-toggle:hover {
        background: var(--gray-800);
    }
    .debug-panel {
        position: fixed;
        bottom: 72px;
        right: 20px;
        z-index: 1000;
        width: 360px;
        max-height: 78vh;
        overflow-y: auto;
        background: var(--surface);
        border: 1px solid var(--border);
        border-radius: var(--radius-lg);
        box-shadow: var(--shadow-lg);
        padding: 18px;
    }
    .panel-head {
        margin-bottom: 14px;
    }
    .panel-head h4 {
        margin: 0 0 2px;
        font-size: 15px;
    }
    .panel-head p {
        margin: 0;
        font-size: 11px;
        color: var(--text-muted);
    }
    .debug-tabs {
        display: flex;
        gap: 4px;
        margin-bottom: 16px;
        padding: 3px;
        background: var(--surface-muted);
        border-radius: var(--radius);
    }
    .debug-tabs button {
        flex: 1;
        padding: 7px 4px;
        font-size: 12px;
        font-weight: 500;
        border: none;
        border-radius: var(--radius-sm);
        background: transparent;
        color: var(--text-secondary);
        cursor: pointer;
        transition: background 0.15s ease, color 0.15s ease;
    }
    .debug-tabs button:hover {
        color: var(--text);
    }
    .debug-tabs button.active {
        background: var(--surface);
        color: var(--accent);
        box-shadow: var(--shadow-xs);
    }

    form {
        display: flex;
        flex-direction: column;
        gap: 12px;
    }
    label {
        display: flex;
        flex-direction: column;
        gap: 5px;
        font-size: 12px;
        font-weight: 500;
        color: var(--text-secondary);
    }
    label.checkbox {
        flex-direction: row;
        align-items: center;
        gap: 8px;
        font-weight: 400;
    }
    label.checkbox.tight {
        margin-bottom: 10px;
        font-size: 11px;
        color: var(--text-muted);
    }
    input,
    select,
    textarea {
        padding: 7px 10px;
        border: 1px solid var(--border-strong);
        border-radius: var(--radius-sm);
        font-size: 13px;
        font-weight: 400;
        color: var(--text);
        font-family: inherit;
    }
    input[type="checkbox"] {
        padding: 0;
        width: 15px;
        height: 15px;
        accent-color: var(--accent);
    }
    textarea {
        resize: vertical;
        font-family: var(--font-mono);
        font-size: 12px;
    }
    .hint {
        font-size: 11px;
        line-height: 1.45;
        color: var(--text-muted);
        margin: 0;
    }
    button.primary {
        padding: 9px 12px;
        border: none;
        border-radius: var(--radius-sm);
        background: var(--accent);
        color: var(--text-inverse);
        cursor: pointer;
        font-size: 13px;
        font-weight: 500;
        transition: background 0.15s ease;
    }
    button.primary:hover:not(:disabled) {
        background: var(--accent-hover);
    }
    button.primary:disabled {
        background: var(--brand-200);
        cursor: default;
    }

    /* --- Demo scenarios ----------------------------------------------------- */
    .scenario {
        display: flex;
        align-items: center;
        justify-content: space-between;
        gap: 10px;
        padding: 7px 0;
        border-bottom: 1px solid var(--border);
    }
    .scenario:last-child {
        border-bottom: none;
    }
    .scenario.unavailable {
        opacity: 0.6;
    }
    .scenario-title {
        font-size: 12.5px;
        font-weight: 500;
        color: var(--text);
        line-height: 1.3;
    }
    .run-btn {
        flex: none;
        padding: 4px 12px;
        border: 1px solid var(--border-strong);
        border-radius: var(--radius-sm);
        background: var(--surface);
        color: var(--text);
        font-size: 11.5px;
        font-weight: 500;
        cursor: pointer;
    }
    .run-btn:hover:not(:disabled) {
        background: var(--surface-muted);
    }
    .run-btn:disabled {
        color: var(--text-muted);
        cursor: default;
    }
    .pill.manual-pill {
        flex: none;
        font-size: 10px;
    }
    .ran {
        margin-top: 16px;
        padding: 10px 12px;
        background: var(--surface-muted);
        border-radius: var(--radius);
    }
    .ran-title {
        margin: 0 0 6px;
        font-size: 12px;
        font-weight: 600;
    }
    .ran-report {
        margin: 6px 0 0;
        font-size: 11px;
        color: var(--text-muted);
    }

    /* --- Manage ------------------------------------------------------------ */
    .section-head {
        display: flex;
        align-items: center;
        justify-content: space-between;
        margin: 18px 0 8px;
    }
    .section-head.first {
        margin-top: 0;
    }
    .section-head h5 {
        margin: 0;
        font-size: 11px;
        font-weight: 600;
        letter-spacing: 0.04em;
        text-transform: uppercase;
        color: var(--text-muted);
    }
    button.link {
        border: none;
        background: none;
        padding: 0;
        font-size: 11px;
        color: var(--accent);
        cursor: pointer;
    }
    .rows {
        list-style: none;
        margin: 0;
        padding: 0;
        border: 1px solid var(--border);
        border-radius: var(--radius);
        overflow: hidden;
    }
    .rows li {
        display: flex;
        align-items: center;
        gap: 8px;
        padding: 8px 10px;
        font-size: 12px;
        border-top: 1px solid var(--border);
    }
    .rows li:first-child {
        border-top: none;
    }
    .row-id {
        font-family: var(--font-mono);
        font-size: 11px;
        color: var(--text);
        flex-shrink: 0;
    }
    .row-sub {
        color: var(--text-muted);
        font-size: 11px;
        overflow: hidden;
        text-overflow: ellipsis;
        white-space: nowrap;
    }
    .pill {
        margin-left: auto;
        flex-shrink: 0;
        padding: 2px 8px;
        border-radius: var(--radius-pill);
        font-size: 10px;
        font-weight: 500;
        background: var(--surface-muted);
        color: var(--text-secondary);
    }
    .pill.on {
        background: var(--success-50);
        color: var(--success-700);
    }
    .pill.sev.critical {
        background: var(--error-50);
        color: var(--error-700);
    }
    .pill.sev.warning {
        background: var(--warning-50);
        color: var(--warning-700);
    }
    .pill.sev.info {
        background: var(--info-50);
        color: var(--info-700);
    }
    .switch {
        position: relative;
        width: 34px;
        height: 19px;
        flex-shrink: 0;
        padding: 0;
        border: none;
        border-radius: var(--radius-pill);
        background: var(--gray-300);
        cursor: pointer;
        transition: background 0.15s ease;
    }
    .switch.on {
        background: var(--accent);
    }
    .switch .knob {
        position: absolute;
        top: 2px;
        left: 2px;
        width: 15px;
        height: 15px;
        border-radius: 50%;
        background: var(--surface);
        box-shadow: var(--shadow-xs);
        transition: transform 0.15s ease;
    }
    .switch.on .knob {
        transform: translateX(15px);
    }
    .icon-btn {
        display: grid;
        place-items: center;
        width: 26px;
        height: 26px;
        flex-shrink: 0;
        padding: 0;
        border: 1px solid var(--border);
        border-radius: var(--radius-sm);
        background: var(--surface);
        color: var(--text-muted);
        cursor: pointer;
        transition: background 0.15s ease, color 0.15s ease, border-color 0.15s ease;
    }
    .icon-btn.danger:hover {
        background: var(--error-50);
        border-color: var(--error-200);
        color: var(--error-700);
    }
    .inline-form {
        display: flex;
        gap: 8px;
    }
    .inline-form input {
        flex: 1;
        min-width: 0;
    }
    .danger-btn {
        padding: 7px 12px;
        border: 1px solid var(--error-200);
        border-radius: var(--radius-sm);
        background: var(--error-50);
        color: var(--error-700);
        font-size: 12px;
        font-weight: 500;
        cursor: pointer;
    }
    .danger-btn:disabled {
        opacity: 0.55;
        cursor: default;
    }
    .empty {
        margin: 0;
        padding: 10px;
        font-size: 12px;
        color: var(--text-muted);
        background: var(--surface-subtle);
        border-radius: var(--radius-sm);
    }

    .result {
        margin: 14px 0 0;
        font-size: 12px;
        padding: 9px 11px;
        border-radius: var(--radius-sm);
    }
    .result.ok {
        background: var(--success-50);
        color: var(--success-700);
    }
    .result.err {
        background: var(--error-50);
        color: var(--error-700);
    }
</style>