<script lang="ts">
    // A small set of line icons, drawn inline so there is no icon font or sprite sheet to load and
    // nothing to go missing offline. Stroke-based at 1.6 so they stay legible at 18-20px.
    export let name: keyof typeof paths;
    export let size = 18;

    const paths = {
        check: "M20 6 9 17l-5-5",
        x: "M18 6 6 18M6 6l12 12",
        play: "M6 4.5v15l12-7.5z",
        clock: "M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z",
        shield: "M12 3 4.5 6v6c0 4.2 3 7.8 7.5 9 4.5-1.2 7.5-4.8 7.5-9V6L12 3z",
        refresh: "M3 12a9 9 0 0 1 15.5-6.2M21 12a9 9 0 0 1-15.5 6.2M18 3v5h-5M6 21v-5h5",
        percent: "M19 5 5 19M7.5 9.5a2 2 0 1 1 0-4 2 2 0 0 1 0 4zM16.5 18.5a2 2 0 1 1 0-4 2 2 0 0 1 0 4z",
        warning: "M12 9v4M12 17h.01M10.3 3.9 1.8 18a2 2 0 0 0 1.7 3h17a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z",
        trash: "M3 6h18M8 6V4h8v2M19 6l-1 14H6L5 6M10 11v5M14 11v5",
        plus: "M12 5v14M5 12h14",
        power: "M12 3v9M18.4 6.6a9 9 0 1 1-12.8 0",
    } as const;
</script>

<svg
    width={size}
    height={size}
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.6"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    focusable="false"
>
    <path d={paths[name]} />
</svg>
