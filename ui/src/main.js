import { createApp } from "vue";
import { setWorkerUrl } from "maplibre-gl";
import maplibreWorkerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url";
import App from "./App.vue";

// MapLibre GL v6 is ESM-only and cannot locate its worker from inside a bundle,
// so point it at the worker file emitted by Vite.
setWorkerUrl(maplibreWorkerUrl);

createApp(App).mount("#app");
