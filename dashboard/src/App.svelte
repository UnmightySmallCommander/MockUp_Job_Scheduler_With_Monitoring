<script lang="ts">
    import GlobalBar from "./lib/GlobalBar.svelte";
    import DebugMenu from "./lib/DebugMenu.svelte";
    import { currentPath, parsePath, navigate } from "./lib/router";

    import Overview from "./routes/Overview.svelte";
    import Runs from "./routes/Runs.svelte";
    import Queues from "./routes/Queues.svelte";
    import Workers from "./routes/Workers.svelte";
    import Schedules from "./routes/Schedules.svelte";
    import Alerts from "./routes/Alerts.svelte";
    import PII from "./routes/PII.svelte";
    import Monitoring from "./routes/Monitoring.svelte";
    import Components from "./routes/Components.svelte";
    import LiveActivity from "./routes/LiveActivity.svelte";

    const pages: PageName[] = [
        "Overview", "Runs", "Queues", "Workers",
        "Schedules", "Alerts", "PII", "Monitoring", 
        "Components", "LiveActivity",
    ];

    const pageComponents = {
        "Overview": Overview,
        "Runs": Runs,
        "Queues": Queues,
        "Workers": Workers,
        "Schedules": Schedules,
        "Alerts": Alerts,
        "PII": PII,
        "Monitoring": Monitoring,
        "Components": Components,
        "LiveActivity": LiveActivity,
    };

    type PageName = keyof typeof pageComponents;

    // Display names only. The URL keys stay derived from the PageName (toKey below), so
    // adding a label here never changes a link or breaks a pasted URL.
    const pageLabels: Record<PageName, string> = {
        "Overview": "Overview",
        "Runs": "Runs",
        "Queues": "Queues",
        "Workers": "Workers",
        "Schedules": "Schedules",
        "Alerts": "Alerts",
        "PII": "PII",
        "Monitoring": "Monitoring",
        "Components": "Components",
        "LiveActivity": "Live Activity",
    };

    // router.ts's URL keys are lowercase ("alerts"), your page names are
    // capitalized ("Alerts") — this pair of maps converts between them so
    // neither side has to change its own convention.
    const toKey = (page: PageName): string => page.toLowerCase();
    const toPage = (key: string): PageName | null =>
        pages.find(p => toKey(p) === key) ?? null;

    // derived from the URL, not a local variable — this is what makes the
    // page respond to the address bar, back/forward, and pasted links
    $: activePage = toPage(parsePath($currentPath).page) ?? "Overview";
</script>

<div class="dashboard">
    <aside class="sidebar">
        <div class="brand">
            <span class="brand-mark" aria-hidden="true">
                <svg width="18" height="18" viewBox="0 0 20 20" fill="none">
                    <rect x="2" y="9" width="3.4" height="9" rx="1.2" fill="currentColor" />
                    <rect x="8.3" y="5" width="3.4" height="13" rx="1.2" fill="currentColor" opacity="0.75" />
                    <rect x="14.6" y="2" width="3.4" height="16" rx="1.2" fill="currentColor" opacity="0.5" />
                </svg>
            </span>
            <h1>MTL Scheduler</h1>
        </div>

        <p class="nav-label">Menu</p>

        <nav>
            {#each pages as page}
                <button
                    class:active={activePage === page}
                    onclick={() => navigate(`/${toKey(page)}`)}
                >
                    {pageLabels[page]}
                </button>
            {/each}
        </nav>
    </aside>

    <main>
        <header>
            <h2>{pageLabels[activePage]}</h2>
        </header>

        <GlobalBar />

        <section class="content">
            <svelte:component this={pageComponents[activePage]} />
        </section>
    </main>
</div>

<DebugMenu />

<style>
    .dashboard {
        display: flex;
        min-height: 100vh;
        background: var(--app-bg);
    }

    .sidebar {
        width: 260px;
        flex-shrink: 0;
        padding: 20px 16px;
        background: var(--surface);
        border-right: 1px solid var(--border);
        position: sticky;
        top: 0;
        height: 100vh;
        overflow-y: auto;
    }

    .brand {
        display: flex;
        align-items: center;
        gap: 10px;
        padding: 0 8px;
        margin-bottom: 28px;
    }

    .brand-mark {
        display: grid;
        place-items: center;
        width: 32px;
        height: 32px;
        border-radius: var(--radius);
        background: var(--accent);
        color: var(--text-inverse);
        flex-shrink: 0;
    }

    .sidebar h1 {
        font-size: 17px;
        font-weight: 600;
        margin: 0;
        white-space: nowrap;
    }

    .nav-label {
        margin: 0 0 8px 8px;
        font-size: 11px;
        font-weight: 600;
        letter-spacing: 0.06em;
        text-transform: uppercase;
        color: var(--text-faint);
    }

    nav {
        display: flex;
        flex-direction: column;
        gap: 2px;
    }

    nav button {
        display: flex;
        align-items: center;
        padding: 9px 12px;
        text-align: left;
        background: none;
        border: none;
        border-radius: var(--radius-sm);
        color: var(--text-secondary);
        font-size: 14px;
        cursor: pointer;
        transition: background 0.15s ease, color 0.15s ease;
    }

    nav button:hover {
        background: var(--surface-muted);
        color: var(--text);
    }

    nav button.active {
        font-weight: 500;
        background: var(--accent-soft);
        color: var(--accent);
    }

    main {
        flex: 1;
        min-width: 0;
    }

    header {
        padding: 18px 24px;
        background: var(--surface);
        border-bottom: 1px solid var(--border);
    }

    header h2 {
        margin: 0;
        font-size: 20px;
    }

    .content {
        padding: 24px;
    }

    /* Batch 7 (RFC-009 §22): on a narrow screen the sidebar becomes a strip above the page instead of taking 220px from it. */
    @media (max-width: 900px) {
        .dashboard {
            flex-direction: column;
        }
        .sidebar {
            width: auto;
            height: auto;
            position: static;
            border-right: none;
            border-bottom: 1px solid var(--border);
            padding: 12px 16px;
        }
        .brand {
            margin-bottom: 12px;
        }
        .nav-label {
            display: none;
        }
        nav {
            flex-direction: row;
            flex-wrap: wrap;
        }
        main {
            min-width: 0;
        }
        .content {
            padding: 12px 16px;
        }
    }
</style>