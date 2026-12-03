/**
 * One chart theme for the whole dashboard, so every Chart.js canvas reads as part of the same
 * system as the cards and tables around it.
 *
 * Colour choices, and why they are what they are:
 *
 * Succeeded/failed is a STATUS encoding, not an identity one, so it uses the reserved status
 * colours. Those two are green and red, which is the one pair colour-blind readers cannot
 * separate: measured deuteranope separation between them is ΔE 4.1, well under the 8 the
 * categorical gate wants. The mitigation is that no chart here leans on hue alone — the outcome
 * breakdown is a labelled horizontal bar per status (name and count in text beside every bar),
 * the trend chart is a single series, and the gauge is one value with the number written in the
 * middle. Hue is decoration on top of a label in all three, never the carrier.
 *
 * SERIES_BLUE is categorical slot 1, used wherever a chart shows plain magnitude with no
 * good/bad reading.
 */

export const CHART_COLORS = {
    // status (reserved — never used for "just another series")
    good: "#0ca30c",
    warning: "#fab219",
    serious: "#ec835a",
    critical: "#d03b3b",
    // categorical
    blue: "#2a78d6",
    violet: "#6250d6",
    // ink / furniture, kept in step with app.css
    text: "#101828",
    textMuted: "#667085",
    grid: "#e4e7ec",
    surface: "#ffffff",
} as const;

export const CHART_FONT =
    'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif';

/** Tooltip styling shared by every chart: dark surface, generous padding, no colour box. */
const tooltip = {
    backgroundColor: "#1d2939",
    titleColor: "#f9fafb",
    bodyColor: "#e4e7ec",
    padding: 10,
    cornerRadius: 8,
    displayColors: false,
    titleFont: { family: CHART_FONT, size: 12, weight: 600 as const },
    bodyFont: { family: CHART_FONT, size: 12 },
};

/** Base options every chart starts from. Charts override what they need on top. */
export function baseOptions() {
    return {
        responsive: true,
        maintainAspectRatio: false,
        animation: { duration: 300 },
        plugins: {
            legend: { display: false },
            tooltip,
        },
        scales: {
            x: {
                grid: { display: false },
                border: { display: false },
                ticks: {
                    color: CHART_COLORS.textMuted,
                    font: { family: CHART_FONT, size: 11 },
                    maxRotation: 0,
                    autoSkipPadding: 12,
                },
            },
            y: {
                beginAtZero: true,
                border: { display: false },
                grid: { color: CHART_COLORS.grid, drawTicks: false },
                ticks: {
                    color: CHART_COLORS.textMuted,
                    font: { family: CHART_FONT, size: 11 },
                    padding: 8,
                    precision: 0,
                },
            },
        },
    };
}
