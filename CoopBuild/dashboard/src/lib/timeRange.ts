import type { TimeRange } from "./stores";

// How far back each range reaches, in milliseconds. "all" and "custom" are deliberately absent:
// an absent entry means "no lower bound", which is what every caller below falls back to.
const RANGE_MS: Record<string, number> = {
    "15m": 15 * 60 * 1000,
    "1h": 60 * 60 * 1000,
    "6h": 6 * 60 * 60 * 1000,
    "24h": 24 * 60 * 60 * 1000,
    "7d": 7 * 24 * 60 * 60 * 1000,
};

/** The window length for a range, or null when the range has no lower bound ("all"). */
export function rangeMs(range: TimeRange): number | null {
    return RANGE_MS[range] ?? null;
}

/** The lower bound for a range, or null for "all". */
export function rangeStart(range: TimeRange, now: Date = new Date()): Date | null {
    const ms = rangeMs(range);
    return ms === null ? null : new Date(now.getTime() - ms);
}

/** "&created_from=..." for a range, or "" for "all". Note the leading "&" — callers append to an existing query. */
export function createdFromParam(range: TimeRange, now: Date = new Date()): string {
    const start = rangeStart(range, now);
    return start ? `&created_from=${start.toISOString()}` : "";
}

/**
 * How wide a bucket should be when charting a range, so a chart lands near `targetBuckets` bars
 * rather than one per millisecond. `spanMs` is the span actually being charted, which for "all"
 * is worked out from the oldest row rather than the range.
 */
export function bucketMsFor(spanMs: number, targetBuckets = 24): number {
    const steps = [
        60 * 1000, // 1m
        5 * 60 * 1000,
        15 * 60 * 1000,
        30 * 60 * 1000,
        60 * 60 * 1000, // 1h
        3 * 60 * 60 * 1000,
        6 * 60 * 60 * 1000,
        12 * 60 * 60 * 1000,
        24 * 60 * 60 * 1000, // 1d
        7 * 24 * 60 * 60 * 1000,
        30 * 24 * 60 * 60 * 1000,
    ];
    const ideal = spanMs / targetBuckets;
    return steps.find(s => s >= ideal) ?? steps[steps.length - 1];
}

/** A short axis label for a bucket start, at a resolution that suits the bucket width. */
export function bucketLabel(start: number, bucketMs: number): string {
    const d = new Date(start);
    if (bucketMs < 60 * 60 * 1000) {
        return d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" });
    }
    if (bucketMs < 24 * 60 * 60 * 1000) {
        return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit" });
    }
    return d.toLocaleDateString(undefined, { month: "short", day: "numeric" });
}
