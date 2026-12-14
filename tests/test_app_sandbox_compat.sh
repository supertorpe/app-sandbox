#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# Basic shim forwarding smoke test
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$TMP/bin"
cat > "$TMP/bin/app-sandbox" <<'FAKE'
#!/usr/bin/env bash
echo "ARGS:$@"
exit 7
FAKE
chmod +x "$TMP/bin/app-sandbox"
PATH="$TMP/bin:$PATH" out="$("$ROOT/sandbox.sh" --version 2>/dev/null || true)"
rc=0
PATH="$TMP/bin:$PATH" "$ROOT/sandbox.sh" --version >/dev/null 2>&1 || rc=$?
[ "$rc" = "7" ] || { echo "expected exit 7, got $rc"; exit 1; }
echo "ok"
