importScripts("/assets/search-core.js");
let index = null;
let version = "";
let refreshed = 0;
let loading = null;
async function ready() {
  if (index && Date.now() - refreshed < 30000) return;
  loading ||= (async () => {
    const response = await fetch("/search/index.json", { credentials: "omit", cache: "no-cache" });
    if (!response.ok) throw new Error("index unavailable");
    const payload = await response.json();
    if (!Array.isArray(payload.items) || typeof payload.version !== "string") throw new Error("invalid index");
    if (!index || version !== payload.version) {
      index = HoshikiSearchCore.createIndex(payload.items);
      version = payload.version;
    }
    refreshed = Date.now();
  })().finally(() => { loading = null; });
  await loading;
}
self.onmessage = async ({ data }) => {
  try {
    await ready();
    self.postMessage({ id: data.id, result: HoshikiSearchCore.search(index, data.options) });
  } catch {
    self.postMessage({ id: data.id, error: "目前無法載入搜尋資料，請稍後重試。" });
  }
};
