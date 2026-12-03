// Mirrors the backend's ENABLE_DEBUG_ENDPOINTS=true gate (internal/config/flags.go): the debug menu's schedule/alert tabs call
// POST /debug/schedules and /debug/alerts, which only exist on a backend started with that flag. Showing the menu on a
// backend without it just means those two tabs 404 — the panel surfaces that as its error message rather than hiding itself,
// since there is no cheap way from the browser to know the backend's flag in advance.
//
// Default ON (this is a demo/testing tool, meant to be visible without extra setup). Set VITE_ENABLE_DEBUG_MENU=false in
// .env to hide it, e.g. for a build that will be screen-shared or deployed somewhere the debug menu shouldn't appear.
export const debugMenuEnabled: boolean = import.meta.env.VITE_ENABLE_DEBUG_MENU !== "false";
