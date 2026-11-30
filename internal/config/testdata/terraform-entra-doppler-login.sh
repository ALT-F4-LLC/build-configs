#!/usr/bin/env bash
set -euo pipefail

repo="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

awk '/^doppler-login:$/ { recipe = 1; next }
     recipe && /^[^[:space:]]/ { exit }
     recipe { sub(/^    /, ""); print }' "${repo}/justfile" >"${work}/login.sh"
mkdir "${work}/bin"
cat >"${work}/bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "$*" in
  *https://example.invalid/oidc\?request=1\&audience=https://github.com/ALT-F4-LLC*)
    printf '%s\n' '{"value":"test-oidc-token"}' ;;
  *https://api.doppler.com/v3/auth/oidc*)
    jq -e '. == {token: "test-oidc-token", identity: "test-identity"}' >/dev/null
    printf '%s\n' '{"token":"test-doppler-token"}' ;;
  *) echo 'Unexpected curl invocation' >&2; exit 1 ;;
esac
EOF
chmod +x "${work}/bin/curl"

login() {
  env -i PATH="${work}/bin:${PATH}" \
    ACTIONS_ID_TOKEN_REQUEST_URL='https://example.invalid/oidc?request=1' \
    ACTIONS_ID_TOKEN_REQUEST_TOKEN=test-request-token \
    GITHUB_REPOSITORY_OWNER=ALT-F4-LLC GITHUB_ENV="${work}/github-env" \
    "$@" bash "${work}/login.sh"
}

for state in unset empty; do
  args=()
  if [[ "${state}" == empty ]]; then args+=(DOPPLER_IDENTITY_ID=); fi
  if login "${args[@]}" >"${work}/stdout" 2>"${work}/stderr"; then
    echo "Expected failure with ${state} identity" >&2
    exit 1
  fi
  grep -q 'DOPPLER_IDENTITY_ID: set DOPPLER_IDENTITY_ID' "${work}/stderr"
  if grep -q 'token: unbound variable' "${work}/stderr"; then exit 1; fi
  test ! -e "${work}/github-env"
done

login DOPPLER_IDENTITY_ID=test-identity >"${work}/stdout" 2>"${work}/stderr"
grep -qx 'DOPPLER_TOKEN=test-doppler-token' "${work}/github-env"
grep -qx '::add-mask::test-oidc-token' "${work}/stdout"
grep -qx '::add-mask::test-doppler-token' "${work}/stdout"
echo 'Doppler login checks passed (missing/empty identity and stubbed token exchange).'
