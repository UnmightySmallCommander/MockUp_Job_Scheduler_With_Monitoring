// Pure helpers for the PII policy card (RFC-006 §32 pii.policy_drift_detected).

import type { PolicyDrift } from "./api";

export function shortChecksum(checksum: string | null | undefined): string {
    const c = (checksum ?? "").trim();
    return c === "" ? "—" : c.slice(0, 8);
}

// What to tell the operator, or null when there is nothing to say. An unreadable file is reported, but it is not "drift": nothing
// can be said about content that could not be read.
export function driftMessage(drift: PolicyDrift | null | undefined): { kind: "drift" | "unreadable"; text: string } | null {
    if (!drift) return null;
    if (drift.drifted) {
        return {
            kind: "drift",
            text: `The policy file no longer matches the active policy (file ${shortChecksum(drift.file_checksum)}, active ${shortChecksum(drift.active_checksum)}). The engine is still enforcing the active one. Reload the policy to apply the file, or restore the file.`,
        };
    }
    if (drift.file_error) {
        return { kind: "unreadable", text: `Cannot compare the policy file with the active policy: ${drift.file_error}.` };
    }
    return null;
}

// ---- PRD 5 ---------------------------------------------------------------------------------------------------------------------

// A detector's version as text. A detector the policy gave no version says so plainly instead of pretending ("(unversioned)" used to be
// printed for every detector, because none had one).
export function detectorVersionText(version: string | null | undefined): string {
    const v = (version ?? "").trim();
    return v === "" ? "no version" : `v${v}`;
}

// The PII column of the run list. The status says what the policy DID (RFC-006 §24): TRANSFORMED = redacted or masked, BLOCKED = a BLOCK rule
// matched, DETECTED = found and left alone. The server decides the status; this only words it.
export function scanStatusLabel(status: string | null | undefined, findings: number): string {
    const n = findings > 0 ? ` (${findings})` : "";
    switch (status) {
        case "SCAN_ERROR": return "Scan Error";
        case "SCANNING": return "Scanning";
        case "BLOCKED": return `Blocked${n}`;
        case "TRANSFORMED": return `Transformed${n}`;
        case "CLEAN": return "Clean";
    }
    if (findings > 0) return `${findings} found`;
    return status || "—";
}

// The values of the "PII scan status" filter, in the order an operator reads them.
export const SCAN_STATUS_FILTERS: { value: string; label: string }[] = [
    { value: "", label: "All" },
    { value: "CLEAN", label: "Clean" },
    { value: "DETECTED", label: "Detected (left as is)" },
    { value: "TRANSFORMED", label: "Transformed" },
    { value: "BLOCKED", label: "Blocked" },
    { value: "SCAN_ERROR", label: "Scan Error" },
];

// How an activation reads in the history table: a rollback is called out, because it is a person undoing a policy.
export function triggerLabel(trigger: string | null | undefined): string {
    switch (trigger) {
        case "ROLLBACK": return "Rollback";
        case "MANUAL_RELOAD": return "Reload";
        case "STARTUP": return "Startup";
    }
    return trigger || "—";
}

// The confirmation shown before a rollback. It names the revision and says what will happen, because the click changes what the engine
// does to every task from then on.
export function rollbackPrompt(rev: { name: string; version: number; checksum: string }): string {
    return `Roll back to ${rev.name} v${rev.version} (${shortChecksum(rev.checksum)})?\n\nIt becomes the active policy for every new task and the policy file is rewritten to match. History records this as a rollback.`;
}
