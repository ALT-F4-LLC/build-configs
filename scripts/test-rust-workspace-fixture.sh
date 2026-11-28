#!/usr/bin/env bash
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
fixture="$(mktemp -d)"
trap 'rm -rf "$fixture"' EXIT

cp -R "$root/internal/config/testdata/rust-workspace-ci-fixture/." "$fixture/"
donor_lock_before="$(sha256sum "$root/Vorpal.lock" | cut -d' ' -f1)"
cp "$root/Vorpal.lock" "$fixture/Vorpal.lock"
test "$(sha256sum "$fixture/Vorpal.lock" | cut -d' ' -f1)" = "$donor_lock_before"
cd "$fixture"
"$root/dist/build-configs" generate
generation_before="$(find . -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1)"
"$root/dist/build-configs" generate
generation_after="$(find . -type f -print0 | sort -z | xargs -0 sha256sum | sha256sum | cut -d' ' -f1)"
test "$generation_before" = "$generation_after"

lock_before="$(sha256sum Vorpal.lock | cut -d' ' -f1)"
app_locks_before="$(sha256sum Cargo.lock web/pnpm-lock.yaml bun.lock)"
bash .github/vorpal-shell.sh "$fixture/ci-template-commands.sh"
lock_after="$(sha256sum Vorpal.lock | cut -d' ' -f1)"
app_locks_after="$(sha256sum Cargo.lock web/pnpm-lock.yaml bun.lock)"
test "$donor_lock_before" = "$lock_before"
test "$donor_lock_before" = "$lock_after"
test "$(sha256sum "$root/Vorpal.lock" | cut -d' ' -f1)" = "$donor_lock_before"
test "$app_locks_before" = "$app_locks_after"
