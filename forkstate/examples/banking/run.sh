#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd -- "$SCRIPT_DIR/../.." && pwd)"

if [[ ! -f "$REPO_ROOT/go.mod" ]]; then
    echo "Error: could not locate FORKSTATE repository root." >&2
    exit 1
fi

if [[ $# -gt 1 ]]; then
    echo "Usage: $0 [project-directory]" >&2
    exit 1
fi

if [[ $# -eq 1 ]]; then
    PROJECT_DIR="$1"
else
    PROJECT_DIR="$(mktemp -d "${TMPDIR:-/tmp}/forkstate-banking-XXXXXX")"
fi

if [[ -e "$PROJECT_DIR/.forkstate" ]]; then
    echo "Error: FORKSTATE project already exists at: $PROJECT_DIR" >&2
    exit 1
fi

BUILD_DIR="$(mktemp -d)"
trap 'rm -rf "$BUILD_DIR"' EXIT

BINARY="$BUILD_DIR/forkstate"

run_forkstate() {
    "$BINARY" "$@"
}

echo "========================================"
echo "       FORKSTATE BANKING DEMO"
echo "========================================"
echo
echo "Building FORKSTATE..."
(
    cd "$REPO_ROOT"
    go build -o "$BINARY" ./cmd/forkstate
)

echo
echo "[1/6] Initialising banking project"
run_forkstate init "$PROJECT_DIR"

echo
echo "[2/6] Recording shared execution history"
echo "Initial balance: KSh 100,000"

run_forkstate event append "$PROJECT_DIR" main set balance 100000
run_forkstate event append "$PROJECT_DIR" main add balance 20000
run_forkstate event append "$PROJECT_DIR" main subtract balance 10000

echo
echo "[3/6] Creating alternative execution paths"
echo "Shared history ends at KSh 110,000."

run_forkstate branch fork "$PROJECT_DIR" main experiment-a
run_forkstate branch fork "$PROJECT_DIR" main experiment-b

echo
echo "[4/6] Executing alternative decisions"

echo
echo "Experiment A: withdraw KSh 15,000"
run_forkstate event append "$PROJECT_DIR" experiment-a subtract balance 15000

echo
echo "Experiment B: deposit KSh 30,000"
run_forkstate event append "$PROJECT_DIR" experiment-b add balance 30000

echo
echo "[5/6] Inspecting branch outcomes"
run_forkstate branch list "$PROJECT_DIR"

for branch_name in main experiment-a experiment-b; do
    echo
    echo "----- $branch_name -----"
    run_forkstate branch show "$PROJECT_DIR" "$branch_name"
    run_forkstate state "$PROJECT_DIR" "$branch_name"
done

echo
echo "[6/6] Comparing alternative executions"

run_forkstate compare "$PROJECT_DIR" main experiment-a
run_forkstate compare "$PROJECT_DIR" main experiment-b
run_forkstate compare "$PROJECT_DIR" experiment-a experiment-b

echo
echo "========================================"
echo "DEMONSTRATION COMPLETE"
echo "========================================"
echo "Project data: $PROJECT_DIR"
echo
echo "Explore the preserved project using:"
echo
echo "  cd \"$REPO_ROOT\""
echo "  go run ./cmd/forkstate state \"$PROJECT_DIR\" main"
echo "  go run ./cmd/forkstate log \"$PROJECT_DIR\" main"
echo "  go run ./cmd/forkstate branch list \"$PROJECT_DIR\""
echo
echo "The execution data has been preserved."
echo "The temporary executable has been removed."
