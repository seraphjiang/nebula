#!/usr/bin/env bash
# Record the size of the current build (homepage critical path, every bundle, Go binary, browser metrics) as one line in
# docs/perf/size-history.jsonl and refresh docs/perf/SIZE.md. See docs/PERF.md, "Size tracking".
#
#   scripts/record-size.sh            build everything, measure, record (about 30 s)
#   scripts/record-size.sh --quick    skip the browser metrics (about 15 s)
#
# Meant to be run by hand after a commit, or from a git post-commit hook that you install yourself; nothing here
# installs a hook. Example hook (.git/hooks/post-commit, chmod +x):
#
#   #!/usr/bin/env bash
#   scripts/record-size.sh --quick >/dev/null 2>&1 || true
#
# The hook never fails a commit. The recorded files are left uncommitted in the working tree: commit them with the next
# change (or `git commit -am "size: record"`), which is why the hook does not amend.
set -euo pipefail
cd "$(dirname "$0")/.."
extra=(--browser)
[ "${1:-}" = "--quick" ] && extra=()
# A growth beyond the budget is still recorded (that is the point of a history); the gate is `npm run size` and the views test.
NEBULA_SIZE_ALLOW_GROWTH=1 node tests/perf/size-report.mjs --build --record --no-check "${extra[@]}" >/dev/null
echo "recorded: $(tail -n 1 docs/perf/size-history.jsonl | head -c 300)"
