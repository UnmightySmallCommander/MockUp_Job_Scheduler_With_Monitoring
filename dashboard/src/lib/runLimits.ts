// PRD s24 / s47: a run's per-job-type limits, as the server worked them out (RunLimits in the run list and run detail). The browser only
// displays them. Monitoring only: nothing here (or on the server) stops a running job.

import type { RunLimits } from "./api";

export type LimitStage = RunLimits["stage"];

// What the badge says; "" means show no badge (nothing to flag).
export function stageBadgeLabel(limits: RunLimits | null | undefined): string {
    switch (limits?.stage) {
        case "PAST_EXPECTED":
            return "Past expected";
        case "WARNING":
            return "Approaching timeout";
        case "TIMED_OUT":
            return "Past timeout";
        default:
            return "";
    }
}

// CSS class for the badge: amber for the first two, red for past timeout.
export function stageBadgeClass(limits: RunLimits | null | undefined): string {
    switch (limits?.stage) {
        case "PAST_EXPECTED":
        case "WARNING":
            return "limit-warn";
        case "TIMED_OUT":
            return "limit-bad";
        default:
            return "";
    }
}

// "90s" / "2m" / "1h 5m"; 0 means the limit is not set.
export function formatLimitSeconds(seconds: number | null | undefined): string {
    if (seconds === null || seconds === undefined || Number.isNaN(seconds) || seconds <= 0) return "not set";
    if (seconds < 120) return `${seconds}s`;
    if (seconds < 7200) {
        const m = Math.floor(seconds / 60);
        const s = seconds % 60;
        return s === 0 ? `${m}m` : `${m}m ${s}s`;
    }
    const h = Math.floor(seconds / 3600);
    const m = Math.floor((seconds % 3600) / 60);
    return m === 0 ? `${h}h` : `${h}h ${m}m`;
}

// How far through its timeout the run is, 0-100 (capped); null when there is no timeout or the run has not started.
export function timeoutProgressPercent(limits: RunLimits | null | undefined): number | null {
    if (!limits || limits.timeout_seconds <= 0 || limits.elapsed_seconds === null || limits.elapsed_seconds === undefined) return null;
    return Math.min(100, Math.round((limits.elapsed_seconds / limits.timeout_seconds) * 100));
}
