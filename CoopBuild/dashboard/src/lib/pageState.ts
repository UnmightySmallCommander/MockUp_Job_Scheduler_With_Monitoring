import type { DataState } from "./dataState";

// RFC-009 §18: which of the 8 data states still show the data on screen.
// STALE (a refresh failed, old data kept) and PARTIAL (one dependent source is
// down) keep the content visible and add a note; they never blank the page.
export function showsData(state: DataState): boolean {
    return state === "READY" || state === "REFRESHING" || state === "STALE" || state === "PARTIAL";
}

// The one-line wording for the note above kept data. Pure so a test can pin it.
export function dataStateNote(state: DataState, message: string | null, partialNote: string | null): string | null {
    if (state === "STALE") {
        return `Showing the last data that loaded. The latest refresh failed${message ? `: ${message}` : "."}`;
    }
    if (state === "PARTIAL") {
        return partialNote ? `Some data is unavailable: ${partialNote}` : "Some data is unavailable.";
    }
    return null;
}
