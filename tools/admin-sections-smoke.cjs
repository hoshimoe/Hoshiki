// Legacy command: the split admin runtime uses real rendered fixtures.
// Shell covers lazy init, history, DOM/draft preservation and navigation;
// workflows covers media paging, upload, filters and safe rendering.
// npm test invokes each replacement suite once.
const { execFileSync } = require("node:child_process");
const path = require("node:path");
for (const suite of ["admin-shell-smoke.cjs", "admin-workflows-smoke.cjs"]) {
  execFileSync(process.execPath, [path.join(__dirname, suite)], { stdio: "inherit" });
}
