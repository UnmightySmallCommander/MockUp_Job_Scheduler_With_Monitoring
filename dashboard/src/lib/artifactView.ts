// Pure helpers for the run detail's "Sanitized Logs" panel (PRD 6). The server sanitizes; this only words what it sent.

import type { RunArtifact } from "./api";

const SOURCE_LABELS: Record<string, string> = {
    STRUCTURED_LOG: "Log",
    JOB_RESULT: "Result",
    ERROR_MESSAGE: "Error",
};

export function sourceLabel(source: string | null | undefined): string {
    const s = (source ?? "").trim();
    return SOURCE_LABELS[s] ?? (s === "" ? "Unknown" : s);
}

// What to show in place of a body that is not there, or null when the body is shown. Withheld wins: it is the case where the scan could
// not be trusted, which matters more than the body also having expired.
export function bodyNote(a: Pick<RunArtifact, "withheld" | "body_expired" | "sanitized_body">): string | null {
    if (a.withheld) return "Withheld: the scan could not be trusted, so the text was not stored.";
    if (a.body_expired) return "Expired: the text was removed by the retention sweep. The scan facts below are kept.";
    if (a.sanitized_body === "") return "Empty.";
    return null;
}

export function truncatedNote(a: Pick<RunArtifact, "truncated" | "original_bytes">): string | null {
    return a.truncated ? `Shortened: the original was ${a.original_bytes} bytes.` : null;
}

export function findingsText(count: number | null | undefined): string {
    const n = count ?? 0;
    return n === 1 ? "1 finding" : `${n} findings`;
}

// Artifacts of one attempt together, in the order the server sent them (oldest first).
export function groupByAttempt(artifacts: RunArtifact[]): { attemptId: string; items: RunArtifact[] }[] {
    const groups: { attemptId: string; items: RunArtifact[] }[] = [];
    for (const a of artifacts) {
        const last = groups.find((g) => g.attemptId === a.attempt_id);
        if (last) last.items.push(a);
        else groups.push({ attemptId: a.attempt_id, items: [a] });
    }
    return groups;
}
