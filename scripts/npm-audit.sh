#!/usr/bin/env bash
# Run `npm audit` in the current directory, retrying only when the registry's
# audit service could not be reached.
#
# npm audit exits 1 both for findings and for an unreachable audit endpoint,
# and the registry's advisory endpoints do fail intermittently. A real report
# (with or without findings) always carries "metadata" in its JSON; an
# endpoint failure carries only "message" and "error". Findings fail at once.
# If the service stays unreachable after every attempt, the script fails too:
# no answer is never treated as a pass.
#
# Usage: scripts/npm-audit.sh [npm audit args...]   (default: --audit-level=high)
# NPM_AUDIT_ATTEMPTS (default 4) and NPM_AUDIT_DELAY (seconds, default 15,
# doubled after each failed attempt) tune the retries.
set -uo pipefail

args=("$@")
[ ${#args[@]} -eq 0 ] && args=(--audit-level=high)
attempts="${NPM_AUDIT_ATTEMPTS:-4}"
delay="${NPM_AUDIT_DELAY:-15}"
out="$(mktemp)"
trap 'rm -f "$out"' EXIT

for ((i = 1; i <= attempts; i++)); do
  npm audit "${args[@]}" --json >"$out" 2>/dev/null
  rc=$?
  if node -e 'const r = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8")); process.exit(r.metadata ? 0 : 1)' "$out" 2>/dev/null; then
    # Print the report readably; it passes or fails on npm's own exit code.
    node -e '
      const r = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8"));
      for (const [name, v] of Object.entries(r.vulnerabilities || {})) {
        console.log(v.severity.padEnd(8) + " " + name + " " + (v.range || ""));
      }
      const c = r.metadata.vulnerabilities || {};
      console.log("\n" + (c.total || 0) + " vulnerabilities (critical " + (c.critical || 0) + ", high " + (c.high || 0) +
        ", moderate " + (c.moderate || 0) + ", low " + (c.low || 0) + ")");
    ' "$out"
    if [ "$rc" -eq 0 ]; then
      exit 0
    fi
    echo "npm audit found vulnerabilities at or above the audit level" >&2
    exit "$rc"
  fi
  reason="$(node -e 'try { const r = JSON.parse(require("fs").readFileSync(process.argv[1], "utf8")); console.log(r.message || r.error?.summary || "no report") } catch { console.log("no JSON report") }' "$out")"
  echo "npm audit attempt $i/$attempts: the audit service did not answer ($reason)" >&2
  if [ "$i" -lt "$attempts" ]; then
    sleep "$delay"
    delay=$((delay * 2))
  fi
done

echo "npm audit: the registry's audit service could not be reached after $attempts attempts" >&2
exit 1
