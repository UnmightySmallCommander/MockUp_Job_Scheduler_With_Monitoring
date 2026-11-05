<script lang="ts">
    import { onMount, onDestroy } from "svelte";
    import {
        Chart,
        BarController,
        BarElement,
        DoughnutController,
        ArcElement,
        CategoryScale,
        LinearScale,
        Tooltip,
    } from "chart.js";
    import type { ChartConfiguration } from "chart.js";

    // Only the controllers actually used are registered, so the bundle does not carry
    // every chart type Chart.js ships with.
    Chart.register(BarController, BarElement, DoughnutController, ArcElement, CategoryScale, LinearScale, Tooltip);

    export let config: ChartConfiguration;
    /** A number is pixels; a string is used as-is, so "100%" lets a flex parent decide. */
    export let height: number | string = 240;
    /** Accessible description of what the chart shows; the canvas is aria-hidden without it. */
    export let label = "";

    let canvas: HTMLCanvasElement;
    let chart: Chart | undefined;

    onMount(() => {
        chart = new Chart(canvas, config);
    });

    onDestroy(() => {
        chart?.destroy();
        chart = undefined;
    });

    // Re-render in place when the data changes. Replacing data/options on the live instance and
    // calling update() keeps Chart.js's own animation, which rebuilding the chart would throw away.
    $: if (chart && config) {
        chart.data = config.data;
        if (config.options) chart.options = config.options;
        chart.update();
    }
</script>

<div class="chart-box" style="height: {typeof height === 'number' ? `${height}px` : height}">
    <canvas bind:this={canvas} role="img" aria-label={label}></canvas>
</div>

<style>
    .chart-box {
        position: relative;
        width: 100%;
    }
</style>
