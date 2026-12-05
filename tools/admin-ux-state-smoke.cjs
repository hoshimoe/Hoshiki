// Legacy command: editor covers serialized saves, publication refresh errors,
// draft recovery, late loads and revision paging. Shell covers departure/logout/
// session guards; workflows covers media races and default-cover selection.
// npm test invokes each replacement suite once.
const { execFileSync } = require("node:child_process");
const path = require("node:path");
for (const suite of ["admin-editor-smoke.cjs", "admin-shell-smoke.cjs", "admin-workflows-smoke.cjs"]) {
  execFileSync(process.execPath, [path.join(__dirname, suite)], { stdio: "inherit" });
}
