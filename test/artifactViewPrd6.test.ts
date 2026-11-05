import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { bodyNote, findingsText, groupByAttempt, sourceLabel, truncatedNote } from "../src/lib/artifactView";
import type { RunArtifact } from "../src/lib/api";

const art = (o: Partial<RunArtifact>): RunArtifact => ({
    artifact_id: 1, attempt_id: "a1", source: "STRUCTURED_LOG", sanitized_body: "x", truncated: false, original_bytes: 1, withheld: false,
    body_expired: false, scan_status: "CLEAN", finding_count: 0, policy_name: "p", policy_version: 1, produced_at: "2026-01-01T00:00:00Z", ...o,
});

describe("sourceLabel", () => {
    it("words the three sources and passes an unknown one through", () => {
        expect(sourceLabel("STRUCTURED_LOG")).toBe("Log");
        expect(sourceLabel("JOB_RESULT")).toBe("Result");
        expect(sourceLabel("ERROR_MESSAGE")).toBe("Error");
        expect(sourceLabel("FUTURE_KIND")).toBe("FUTURE_KIND");
        expect(sourceLabel(undefined)).toBe("Unknown");
    });
});

describe("bodyNote", () => {
    it("is null when there is a body to show", () => {
        expect(bodyNote(art({}))).toBeNull();
    });
    it("says withheld before expired, and never shows text for either", () => {
        expect(bodyNote(art({ withheld: true, body_expired: true, sanitized_body: "" }))).toMatch(/^Withheld/);
        expect(bodyNote(art({ body_expired: true, sanitized_body: "" }))).toMatch(/^Expired/);
    });
    it("says empty for an empty body", () => {
        expect(bodyNote(art({ sanitized_body: "" }))).toBe("Empty.");
    });
});

describe("truncatedNote / findingsText / groupByAttempt", () => {
    it("reports the original size only when truncated", () => {
        expect(truncatedNote(art({}))).toBeNull();
        expect(truncatedNote(art({ truncated: true, original_bytes: 9000 }))).toContain("9000");
    });
    it("pluralises findings", () => {
        expect(findingsText(0)).toBe("0 findings");
        expect(findingsText(1)).toBe("1 finding");
        expect(findingsText(undefined)).toBe("0 findings");
    });
    it("groups by attempt, keeping the server's order", () => {
        const g = groupByAttempt([art({ artifact_id: 1, attempt_id: "a1" }), art({ artifact_id: 2, attempt_id: "a2" }), art({ artifact_id: 3, attempt_id: "a1" })]);
        expect(g.map((x) => x.attemptId)).toEqual(["a1", "a2"]);
        expect(g[0].items.map((i) => i.artifact_id)).toEqual([1, 3]);
    });
});

describe("source lint: the panel shows text, never HTML", () => {
    const panel = readFileSync("src/lib/RunArtifactsPanel.svelte", "utf8");
    it("renders no raw HTML and is mounted in the run list", () => {
        expect(panel).not.toMatch(/\{@html/);
        expect(panel).toContain("<pre>{a.sanitized_body}</pre>");
        expect(readFileSync("src/lib/RunList.svelte", "utf8")).toContain("<RunArtifactsPanel runId={row.JobId} />");
    });
});
