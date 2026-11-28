set -euo pipefail

pnpm install --lockfile=false
pnpm run typecheck
just check
just test
just package
just image
