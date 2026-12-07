#!/usr/bin/env bash
# get.sh checksum regression test — no network, nothing installed.
#
# Runs the checksum block extracted verbatim from get.sh (the lines between
# the two markers below, kept in sync by this test) against dummy payloads,
# under conditions a stock Mac has and a GitHub runner does not:
#
#   1. stock-macos: a PATH with NO sha256sum (only shasum). This is the
#      regression guard for the pipefail abort: with `set -euo pipefail`,
#      a bare `sha256sum ... | awk` exits 127 and kills get.sh before its
#      shasum fallback runs. CI macos runners ship GNU coreutils on PATH,
#      so hiding sha256sum via a minimal tool dir is what makes this test
#      bite on ANY runner (Linux included).
#   2. gnu-linux: a PATH where sha256sum is the only hasher.
#   3. tampered payload with no hasher available: must fail closed.
#
# Usage: bash tests/get_checksum_test.sh   (from the repo root or anywhere)
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GET_SH="${GET_SH:-${REPO_ROOT}/get.sh}"   # GET_SH override for local experiments
[[ -f "${GET_SH}" ]] || { echo "FAIL: get.sh not found at ${GET_SH} (run from the repo)"; exit 1; }

HAVE_SHA256SUM=0
command -v sha256sum >/dev/null 2>&1 && HAVE_SHA256SUM=1
HAVE_SHASUM=0
command -v shasum >/dev/null 2>&1 && HAVE_SHASUM=1
if [[ "${HAVE_SHA256SUM}" != 1 && "${HAVE_SHASUM}" != 1 ]]; then
  echo "FAIL: neither sha256sum nor shasum is available on this host; cannot compute the expected checksum"
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT

# Extract the checksum block verbatim. Markers are the existing lines in
# get.sh; if either disappears the test fails loudly instead of silently
# testing nothing.
BEGIN_MARK='if \[\[ "\${AGY_BYOM_SKIP_CHECKSUM:-}" == "1" \]\]; then'
END_MARK='say "✓ Checksum verified"'
awk "/${BEGIN_MARK}/,/^  fi\$/" "${GET_SH}" > "${WORK}/block.sh"
grep -q 'sha256sum' "${WORK}/block.sh" \
  || { echo "FAIL: could not extract checksum block from get.sh (markers changed?)"; exit 1; }
grep -q "${END_MARK}" "${WORK}/block.sh" \
  || { echo "FAIL: extracted block does not reach 'Checksum verified'"; exit 1; }
# The pipefail guard: without `|| true` the sha256sum pipeline aborts the
# script on stock macOS before the shasum fallback can run.
grep -q "sha256sum .*|| true" "${WORK}/block.sh" \
  || { echo "FAIL: sha256sum call is not pipefail-safe (missing '|| true')"; exit 1; }
grep -q "shasum -a 256 .*|| true" "${WORK}/block.sh" \
  || { echo "FAIL: shasum fallback is not pipefail-safe (missing '|| true')"; exit 1; }

# Minimal tool dirs: exec-wrapper scripts for exactly the utilities the
# block needs. This is how sha256sum is "removed" even on runners that ship
# coreutils. Wrappers (not symlinks) because macOS /usr/bin/perl is a
# version-dispatcher that refuses to run a symlinked shasum ("no
# alternatives found"); exec'ing the real path preserves argv[0].
mkdir -p "${WORK}/bin-stock-macos" "${WORK}/bin-gnu-linux" "${WORK}/bin-nohash"
add_tool() { # $1=dir $2=name $3=real-path
  printf '#!/bin/sh\nexec "%s" "$@"\n' "$3" > "$1/$2"
  chmod +x "$1/$2"
}
for t in awk printf cat rm; do
  p="$(command -v "$t")"
  add_tool "${WORK}/bin-stock-macos" "$t" "$p"
  add_tool "${WORK}/bin-gnu-linux" "$t" "$p"
  add_tool "${WORK}/bin-nohash" "$t" "$p"
done
if [[ "${HAVE_SHASUM}" == 1 ]]; then
  add_tool "${WORK}/bin-stock-macos" shasum "$(command -v shasum)"
else
  # No shasum on this host: fake it with sha256sum, whose output format
  # ("<hash>  <file>") is identical to `shasum -a 256`. The "-a 256"
  # argument of the real shasum has to be swallowed explicitly.
  printf '#!/bin/sh\nif [ "$1" = "-a" ]; then shift 2; fi\nexec "%s" "$@"\n' "$(command -v sha256sum)" > "${WORK}/bin-stock-macos/shasum"
  chmod +x "${WORK}/bin-stock-macos/shasum"
fi
if [[ "${HAVE_SHA256SUM}" == 1 ]]; then
  add_tool "${WORK}/bin-gnu-linux" sha256sum "$(command -v sha256sum)"
else
  # On a stock Mac, fake GNU sha256sum with shasum (identical output format).
  printf '#!/bin/sh\nexec "%s" -a 256 "$@"\n' "$(command -v shasum)" > "${WORK}/bin-gnu-linux/sha256sum"
  chmod +x "${WORK}/bin-gnu-linux/sha256sum"
fi

printf 'dummy release binary\n' > "${WORK}/payload"
ASSET="agy-byom-test-amd64"
if [[ "${HAVE_SHA256SUM}" == 1 ]]; then
  GOOD_SUM="$(sha256sum "${WORK}/payload" | awk '{print $1}')"
else
  GOOD_SUM="$(shasum -a 256 "${WORK}/payload" | awk '{print $1}')"
fi
printf '%s  %s\n' "${GOOD_SUM}" "${ASSET}" > "${WORK}/SHA256SUMS.txt"

# Harness: run the extracted block verbatim as get.sh would (same shell
# options, same variable names). curl is stubbed to emit the local
# SHA256SUMS fixture, so the block's own fetch/parse/die logic is exercised
# with no network. BASE_URL is a dummy used only in messages.
run_case() { # $1=sums-file $2=payload (PATH set by caller)
  # "${BASH}" is this interpreter's absolute path: the minimal PATH
  # deliberately contains no bash, matching how get.sh runs commands.
  "${BASH}" -c '
    set -euo pipefail
    say() { printf "%s\n" "$*"; }
    die() { printf "Error: %s\n" "$*" >&2; exit 1; }
    curl() { cat "${SUMS_FILE}"; }
    ASSET="$1"; TMP_FILE="$2"; SUMS_FILE="$3"
    BASE_URL="https://invalid.example/never-fetched"
    source /dev/stdin
  ' _ "${ASSET}" "$2" "$1" < "${WORK}/block.sh"
}

fails=0
check() { # $1=name $2=expected_rc $3=bindir $4=sums $5=payload $6=expect_output ("verified"|"none")
  local name="$1" want_rc="$2" out rc
  set +e
  out="$(PATH="$3" run_case "$4" "$5" 2>&1)"
  rc=$?
  set -e
  local ok=1
  [[ "${rc}" == "${want_rc}" ]] || ok=0
  if [[ "$6" == "verified" ]]; then
    printf '%s' "${out}" | grep -q '✓ Checksum verified' || ok=0
  fi
  if [[ "${ok}" == 1 ]]; then
    echo "PASS: ${name} (rc=${rc})"
  else
    echo "FAIL: ${name} — want rc=${want_rc}, got rc=${rc}; output: ${out:-<silent>}"
    fails=$((fails + 1))
  fi
}

check "stock-macos (no sha256sum, shasum fallback)" 0 \
  "${WORK}/bin-stock-macos" "${WORK}/SHA256SUMS.txt" "${WORK}/payload" verified
check "gnu-linux (sha256sum path)" 0 \
  "${WORK}/bin-gnu-linux" "${WORK}/SHA256SUMS.txt" "${WORK}/payload" verified

printf 'tampered\n' > "${WORK}/tampered"
check "tampered payload, stock-macos tools" 1 \
  "${WORK}/bin-stock-macos" "${WORK}/SHA256SUMS.txt" "${WORK}/tampered" none
check "no hasher at all fails closed" 1 \
  "${WORK}/bin-nohash" "${WORK}/SHA256SUMS.txt" "${WORK}/payload" none

if [[ "${fails}" != 0 ]]; then
  echo "${fails} case(s) FAILED"
  exit 1
fi
echo "all checksum cases passed"
