// Pure helpers for PRD 7: the cancel button, the retry stage chip and the chain summary. The server decides every fact; this only words it.

// The PRD's seven retry stages, plus "failed" and "cancelled" (a retry run that ended without another retry coming).
const STAGE_LABELS: Record<string, string> = {
    scheduled: "Retry scheduled",
    waiting: "Retry waiting",
    created: "Retry created",
    queued: "Retry queued",
    executing: "Retry executing",
    succeeded: "Retry succeeded",
    exhausted: "Retries exhausted",
    failed: "Retry failed",
    cancelled: "Retry cancelled",
};

const STAGE_HINTS: Record<string, string> = {
    scheduled: "This run failed and a retry run has been created for it.",
    waiting: "A retry run exists but its start time has not come yet.",
    created: "The retry run is due and has not been queued yet.",
    queued: "The retry run is queued for a worker.",
    executing: "A worker is running the retry.",
    succeeded: "The retry run succeeded.",
    exhausted: "The retry budget is spent: nothing more will run.",
    failed: "The retry run failed and will not be retried again.",
    cancelled: "The retry run was cancelled before it started.",
};

// "" for a run with nothing to say about retries (the server sends "" or nothing).
export function retryStageLabel(stage: string | null | undefined): string {
    const s = (stage ?? "").trim();
    if (s === "") return "";
    return STAGE_LABELS[s] ?? s; // a stage this dashboard has not heard of is shown as the server wrote it
}

export function retryStageHint(stage: string | null | undefined): string {
    return STAGE_HINTS[(stage ?? "").trim()] ?? "";
}

// A run can be cancelled only before it starts. The server enforces it (409); this only decides whether to offer the button.
export function canCancel(status: string | null | undefined): boolean {
    const s = (status ?? "").trim();
    return s === "Pending" || s === "Queued";
}

export function cancelConfirmText(runId: string): string {
    return `Cancel run ${runId}? It has not started, so nothing is lost; a cancelled run cannot be started again (use rerun for a new one).`;
}

// 373 -> "6m13s", 27 -> "27s", 3600 -> "1h 0m 0s". null/undefined/negative/NaN -> "—" (not finished yet or not known).
export function summaryDuration(seconds: number | null | undefined): string {
    if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return "—";
    const total = Math.floor(seconds);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h > 0) return `${h}h ${m}m ${s}s`;
    if (m > 0) return `${m}m${s}s`;
    return `${s}s`;
}

export function findingsLabel(n: number | null | undefined): string {
    const c = n ?? 0;
    return c === 1 ? "1 finding" : `${c} findings`;
}

// PRD s60 "Alerts: Previous failure". Counts failed runs before the last one.
export function previousFailuresLabel(n: number | null | undefined): string {
    const c = n ?? 0;
    if (c <= 0) return "None";
    return c === 1 ? "Previous failure" : `${c} previous failures`;
}
