// PRD s14 / s15 / s42: what a worker row shows beyond its health. The server works the numbers out (uptime, held attempts, whether the
// process is on the current PII policy); these helpers only format them. A field missing from an older backend reads as "unknown",
// never as a made-up zero.

import type { WorkerListItem } from "./api";

// 59 -> "59s", 3600 -> "1h 0m", 90061 -> "1d 1h". Missing, negative or non-finite -> "—".
export function uptimeLabel(seconds: number | null | undefined): string {
    if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) return "—";
    const s = Math.floor(seconds);
    if (s < 60) return `${s}s`;
    const m = Math.floor(s / 60);
    if (m < 60) return `${m}m`;
    const h = Math.floor(m / 60);
    if (h < 24) return `${h}h ${m % 60}m`;
    return `${Math.floor(h / 24)}d ${h % 24}h`;
}

// A process id of 0 or none is a worker that registered before the id was recorded.
export function processLabel(pid: number | null | undefined): string {
    return pid && pid > 0 ? String(pid) : "—";
}

// The queues a component consumes: a scheduler or reclaimer consumes none ("none"); an older backend that sends no field shows "—".
export function queuesLabel(queues: string[] | null | undefined): string {
    if (!queues) return "—";
    return queues.length === 0 ? "none" : queues.join(", ");
}

// "2 held" when an OFFLINE worker still holds attempts (the lost-run candidates); empty otherwise.
export function heldLabel(held: number | null | undefined): string {
    return held && held > 0 ? `${held} held` : "";
}

// True only when the server says a live process is on an older PII policy than the last activation.
export function policyOutdated(w: Pick<WorkerListItem, "policy_current">): boolean {
    return w.policy_current === false;
}

// The Workers card: how many workers are offline while still holding attempts, and how many attempts that is.
export function heldSummary(workers: Array<Pick<WorkerListItem, "held_attempts">>): { workers: number; attempts: number } {
    let n = 0;
    let total = 0;
    for (const w of workers) {
        const h = w.held_attempts ?? 0;
        if (h > 0) {
            n += 1;
            total += h;
        }
    }
    return { workers: n, attempts: total };
}
