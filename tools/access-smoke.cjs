// Legacy command: role-aware navigation/permission isolation is exercised by
// real Go fixtures in admin-shell; custom role ID, permission and revision/CAS
// preservation is exercised by admin-workflows.
// npm test invokes each replacement suite once.
const { execFileSync } = require("node:child_process");
const path = require("node:path");
for (const suite of ["admin-shell-smoke.cjs", "admin-workflows-smoke.cjs"]) {
  execFileSync(process.execPath, [path.join(__dirname, suite)], { stdio: "inherit" });
}
