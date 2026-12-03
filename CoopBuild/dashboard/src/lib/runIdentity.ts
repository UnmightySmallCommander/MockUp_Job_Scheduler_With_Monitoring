// PRD s9 / s10.1: how a run came to exist, which job it belongs to, and the descriptive metadata the caller attached. The server sets
// the trigger and the definition id (a caller cannot choose them) and PII-scans every metadata value before it is stored; the browser
// only displays them.

export function triggerLabel(trigger: string | null | undefined): string {
    switch (trigger) {
        case "API":
            return "API submission";
        case "SCHEDULE":
            return "Schedule";
        case "RETRY":
            return "Retry";
        case "RERUN":
            return "Rerun";
        default:
            return "—"; // a run created before the field existed
    }
}

// "adhoc:report" -> "report (ad hoc)"; a schedule id is shown as it is; empty -> "—".
export function definitionLabel(id: string | null | undefined): string {
    if (!id) return "—";
    if (id.startsWith("adhoc:")) return `${id.slice("adhoc:".length) || "?"} (ad hoc)`;
    return id;
}

// Metadata as sorted key/value pairs, so the display does not jump around between refreshes.
export function metadataEntries(meta: Record<string, string> | null | undefined): Array<[string, string]> {
    if (!meta) return [];
    return Object.keys(meta)
        .sort()
        .map((k) => [k, meta[k]] as [string, string]);
}
