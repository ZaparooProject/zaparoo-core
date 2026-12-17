#!/usr/bin/env bash
# shellcheck disable=SC1091,SC2030,SC2031,SC2034,SC2329
# Test-local function overrides are invoked indirectly by sourced installer functions.
# Zaparoo Core installer regression tests.
# Copyright (c) 2026 The Zaparoo Project Contributors.
# SPDX-License-Identifier: GPL-3.0-or-later

set -euo pipefail

if ! command -v python3 >/dev/null 2>&1; then
    printf 'python3 is required to run installer tests\n' >&2
    exit 1
fi

# Tests intentionally set globals consumed by sourced installer functions.
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TEST_TMP="$(mktemp -d)"
trap 'rm -rf "${TEST_TMP}"' EXIT

export HOME="${TEST_TMP}/home"
mkdir -p "${HOME}"

# shellcheck source=../install.sh
source "${ROOT_DIR}/scripts/install.sh"

TESTS_RUN=0

fail() {
    printf 'not ok - %s\n' "$1" >&2
    exit 1
}

assert_equal() {
    local expected="$1"
    local actual="$2"
    local message="$3"
    if [ "${expected}" != "${actual}" ]; then
        fail "${message}: expected '${expected}', got '${actual}'"
    fi
}

assert_contains() {
    local value="$1"
    local expected="$2"
    local message="$3"
    if [[ "${value}" != *"${expected}"* ]]; then
        fail "${message}: '${value}' did not contain '${expected}'"
    fi
}

pass() {
    TESTS_RUN=$((TESTS_RUN + 1))
    printf 'ok %d - %s\n' "${TESTS_RUN}" "$1"
}

make_metadata_fakes() {
    local fixture_dir="$1"
    local fake_bin="$2"

    mkdir -p "${fixture_dir}" "${fake_bin}"
    cat > "${fake_bin}/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
url=""
out=""
while [ $# -gt 0 ]; do
    case "$1" in
        -o)
            out="$2"
            shift 2
            ;;
        http://*|https://*)
            url="$1"
            shift
            ;;
        *) shift ;;
    esac
done
case "${url}" in
    https://api.github.com/*) cp "${FIXTURE_DIR}/release.json" "${out}" ;;
    *) cp "${FIXTURE_DIR}/$(basename "${url}")" "${out}" ;;
esac
EOF
    cat > "${fake_bin}/openssl" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
    chmod +x "${fake_bin}/curl" "${fake_bin}/openssl"
}

test_parse_modes_and_channel() {
    MODE="install"
    CHANNEL="stable"
    parse_args repair --channel beta --yes
    assert_equal "repair" "${MODE}" "mode parsing"
    assert_equal "beta" "${CHANNEL}" "channel parsing"
    assert_equal "1" "${NONINTERACTIVE}" "non-interactive parsing"
    pass "parse installer mode and channel"
}

test_stdin_execution() {
    local output
    output="$(bash -s -- --version < "${ROOT_DIR}/scripts/install.sh")"
    assert_equal "Zaparoo Core Installer v2" "${output}" "stdin installer execution"
    pass "run installer from standard input"
}

test_inherited_tmp_dir_is_preserved() {
    local caller_tmp="${TEST_TMP}/caller-tmp"
    mkdir -p "${caller_tmp}"
    printf 'preserve' > "${caller_tmp}/sentinel"
    TMP_DIR="${caller_tmp}" bash "${ROOT_DIR}/scripts/install.sh" --version >/dev/null
    if [ ! -f "${caller_tmp}/sentinel" ]; then
        fail "installer removed inherited TMP_DIR"
    fi
    pass "preserve inherited temporary directory"
}

test_update_mode_is_rejected() {
    if (MODE="install"; parse_args update >/dev/null 2>&1); then
        fail "removed update mode was accepted"
    fi
    pass "reject removed update mode"
}

test_dry_run_prompts_accept() {
    local response
    DRY_RUN=true
    response="$(prompt_yes_no "Test prompt" "n" 2>/dev/null)"
    DRY_RUN=false
    assert_equal "y" "${response}" "dry-run prompt response"
    pass "auto-accept dry-run prompts"
}

test_signed_release_selection() {
    local fixture_dir="${TEST_TMP}/fixtures-selection"
    local fake_bin="${TEST_TMP}/bin-selection"
    make_metadata_fakes "${fixture_dir}" "${fake_bin}"

    printf 'archive checksums\n' > "${fixture_dir}/checksums.txt"
    printf 'signature' > "${fixture_dir}/checksums.txt.sig"
    printf '{\n  "tag_name": "v2.16.1"\n}\n' > "${fixture_dir}/release.json"

    export FIXTURE_DIR="${fixture_dir}"
    local old_path="${PATH}"
    PATH="${fake_bin}:${PATH}"
    TMP_DIR=""
    CHANNEL="stable"
    ZAPAROO_VERSION=""
    resolve_version >/dev/null
    assert_equal "2.16.1" "${VERSION}" "stable version selection"

    printf '{\n  "tag_name": "v2.17.0-beta.2"\n}\n' > "${fixture_dir}/release.json"
    TMP_DIR=""
    CHANNEL="beta"
    resolve_version >/dev/null
    assert_equal "2.17.0-beta.2" "${VERSION}" "beta version selection"

    TMP_DIR=""
    ZAPAROO_VERSION="v2.15.4"
    resolve_version >/dev/null
    assert_equal "2.15.4" "${VERSION}" "exact version override"
    PATH="${old_path}"
    unset FIXTURE_DIR ZAPAROO_VERSION
    pass "resolve stable, beta, and exact signed archive versions"
}

test_invalid_release_metadata() {
    local fixture_dir="${TEST_TMP}/fixtures-failure"
    local fake_bin="${TEST_TMP}/bin-failure"
    make_metadata_fakes "${fixture_dir}" "${fake_bin}"

    printf 'archive checksums\n' > "${fixture_dir}/checksums.txt"
    printf 'signature' > "${fixture_dir}/checksums.txt.sig"
    printf '{"tag_name":"not-a-version"}\n' > "${fixture_dir}/release.json"

    export FIXTURE_DIR="${fixture_dir}"
    if (PATH="${fake_bin}:${PATH}"; TMP_DIR=""; CHANNEL="stable"; resolve_version >/dev/null 2>&1); then
        fail "invalid release version was accepted"
    fi
    unset FIXTURE_DIR
    pass "reject invalid release metadata"
}

test_core_health_response() {
    core_health_ok "OK" || fail "plain-text Core health response was rejected"
    core_health_ok '{"status":"ok"}' || fail "JSON Core health response was rejected"
    if core_health_ok "not ok"; then
        fail "invalid Core health response was accepted"
    fi
    pass "accept current and legacy Core health responses"
}

# Core answers /health from before its databases open, and a first start after
# an upgrade can spend minutes applying migrations. Every caller of
# verify_core_api treats a failure as grounds to roll the installation back, so
# a slow but healthy start must not count against the verification budget.
#
# The call counter lives in a file because verify_core_api reads curl through a
# command substitution, and a variable incremented in that subshell never
# reaches the caller.
verify_core_api_health_calls() {
    local counter="$1"
    printf '%s\n' "$(($(cat "${counter}") + 1))" >"${counter}"
    cat "${counter}"
}

test_verify_core_api_waits_out_a_reported_startup() {
    local counter="${TEST_TMP}/verify-startup-calls"
    local result
    printf '0\n' >"${counter}"
    result="$(
        sleep() { :; }
        curl() {
            local url="${*: -1}" calls
            if [[ "${url}" == *"/health" ]]; then
                calls="$(verify_core_api_health_calls "${counter}")"
                # Core sends the JSON state only when asked for it.
                if [[ "$*" != *"Accept: application/json"* ]]; then
                    printf 'STARTING'
                    return 0
                fi
                if [ "${calls}" -le 40 ]; then
                    printf '{"status":"starting","state":"starting"}'
                else
                    printf '{"status":"ok","state":"ready"}'
                fi
                return 0
            fi
            printf '{"result":{"version":"9.9.9","platform":"steamos"}}'
        }
        if verify_core_api "9.9.9" >/dev/null; then
            printf 'verified\n'
        else
            printf 'gave up\n'
        fi
    )"
    assert_equal "verified" "${result}" "a reported startup must not fail verification"
    assert_equal "41" "$(cat "${counter}")" \
        "every starting answer is waited on, not charged to the verification budget"
    pass "wait out a Core that reports it is still starting"
}

# A Core that stopped on something a person has to resolve holds the port and
# keeps saying so. Waiting out the full window there only delays the rollback.
test_verify_core_api_gives_up_on_a_reported_failure() {
    local counter="${TEST_TMP}/verify-failed-calls"
    local result
    printf '0\n' >"${counter}"
    result="$(
        sleep() { :; }
        curl() {
            verify_core_api_health_calls "${counter}" >/dev/null
            printf '{"status":"error","state":"failed"}'
        }
        if verify_core_api "9.9.9" >/dev/null; then
            printf 'verified\n'
        else
            printf 'gave up\n'
        fi
    )"
    assert_equal "gave up" "${result}" "a reported failure is final"
    assert_equal "1" "$(cat "${counter}")" "no point asking a second time"
    pass "stop verifying once Core reports a failed start"
}

# The bound still has to exist: a service that answers nothing useful cannot
# hold the installer open forever.
test_verify_core_api_still_gives_up_on_an_unusable_service() {
    local counter="${TEST_TMP}/verify-unusable-calls"
    local result
    printf '0\n' >"${counter}"
    result="$(
        sleep() { :; }
        curl() {
            verify_core_api_health_calls "${counter}" >/dev/null
            printf 'something else entirely'
        }
        if verify_core_api "9.9.9" >/dev/null; then
            printf 'verified\n'
        else
            printf 'gave up\n'
        fi
    )"
    assert_equal "gave up" "${result}" "an unusable service fails verification"
    assert_equal "${CORE_API_VERIFY_ATTEMPTS}" "$(cat "${counter}")" \
        "the verification budget still bounds an unusable service"
    pass "keep a bound on verifying an unusable service"
}

test_api_identity_fields_are_literal() {
    local response='{"result":{"version":"2.17.0+build.1","platform":"steamos"}}'
    assert_equal "2.17.0+build.1" "$(json_string_field version "${response}")" \
        "literal API version"
    assert_equal "steamos" "$(json_string_field platform "${response}")" \
        "literal API platform"
    if [ "$(json_string_field version "${response}")" = "2x17y0+buildZ1" ]; then
        fail "API version punctuation was treated as a pattern"
    fi
    pass "compare API identity fields literally"
}

test_repair_requires_existing_install() {
    APP_PATH="${TEST_TMP}/missing/zaparoo"
    if (repair_steamos >/dev/null 2>&1); then
        fail "repair accepted a missing Core installation"
    fi
    pass "require installed Core for repair"
}

test_steamos_asset_name() {
    VERSION="2.16.1"
    VERSION_TAG="v2.16.1"
    DRY_RUN=true
    local output
    output="$(download_and_extract steamos)"
    assert_contains "${output}" "zaparoo-steamos_amd64-2.16.1.tar.gz" "SteamOS asset selection"
    DRY_RUN=false
    pass "select SteamOS release asset"
}

test_linux_distro_asset_name() {
    local test_distro expected output
    for test_distro in bazzite chimeraos armada ubuntu fedora; do
        case "${test_distro}" in
            bazzite|chimeraos|armada) expected="${test_distro}" ;;
            *) expected="linux" ;;
        esac
        output="$(
            VERSION="2.21.0"
            VERSION_TAG="v2.21.0"
            DRY_RUN=true
            detect_linux_distro() { echo "${test_distro}"; }
            detect_arch() { echo amd64; }
            install_application() { :; }
            install_service() { :; }
            install_desktop() { :; }
            install_hardware() { :; }
            install_linux_generic
        )"
        assert_contains "${output}" "zaparoo-${expected}_amd64-2.21.0.tar.gz" \
            "${test_distro} release asset"
    done
    pass "select distro-specific Linux release asset"
}

make_detect_root() {
    local root="$1"
    rm -rf "${root}"
    mkdir -p "${root}/etc"
}

test_detect_handheld_and_appliance_distros() {
    local root="${TEST_TMP}/detect-root"

    make_detect_root "${root}"
    mkdir -p "${root}/opt/muos"
    printf 'NAME="Debian GNU/Linux"\nID=debian\n' > "${root}/etc/os-release"
    assert_equal "muos" "$(DETECT_ROOT="${root}" detect_linux_distro)" "muOS marker"

    make_detect_root "${root}"
    mkdir -p "${root}/usr/share/knulli"
    : > "${root}/usr/share/knulli/knulli.version"
    printf 'NAME=Batocera\nID=buildroot\n' > "${root}/etc/os-release"
    assert_equal "knulli" "$(DETECT_ROOT="${root}" detect_linux_distro)" \
        "Knulli marker wins over Batocera os-release"

    make_detect_root "${root}"
    mkdir -p "${root}/recalbox/share"
    assert_equal "recalbox" "$(DETECT_ROOT="${root}" detect_linux_distro)" "Recalbox marker"

    make_detect_root "${root}"
    mkdir -p "${root}/opt/retropie"
    printf 'NAME="Raspbian GNU/Linux"\nID=raspbian\n' > "${root}/etc/os-release"
    assert_equal "retropie" "$(DETECT_ROOT="${root}" detect_linux_distro)" "RetroPie marker"

    local theme
    for theme in "ArkOS" "dArkOS"; do
        make_detect_root "${root}"
        mkdir -p "${root}/usr/share/plymouth/themes"
        printf '[script]\ntitle=%s\n' "${theme}" > "${root}/usr/share/plymouth/themes/text.plymouth"
        printf 'NAME="Ubuntu"\nID=ubuntu\n' > "${root}/etc/os-release"
        assert_equal "arkos" "$(DETECT_ROOT="${root}" detect_linux_distro)" "${theme} boot theme"
    done

    make_detect_root "${root}"
    printf 'OS_NAME="ROCKNIX"\nOS_VERSION="20250101"\n' > "${root}/etc/os-release"
    assert_equal "rocknix" "$(DETECT_ROOT="${root}" detect_linux_distro)" "ROCKNIX OS_NAME"

    make_detect_root "${root}"
    printf 'NAME="AmberELEC"\nID="coreelec"\n' > "${root}/etc/os-release"
    assert_equal "amberelec" "$(DETECT_ROOT="${root}" detect_linux_distro)" \
        "AmberELEC is not treated as CoreELEC"

    make_detect_root "${root}"
    printf 'NAME="Lakka"\nID="lakka"\n' > "${root}/etc/os-release"
    assert_equal "lakka" "$(DETECT_ROOT="${root}" detect_linux_distro)" "Lakka os-release"

    make_detect_root "${root}"
    printf 'NAME="Armada OS"\nID=armada\n' > "${root}/etc/os-release"
    assert_equal "armada" "$(DETECT_ROOT="${root}" detect_linux_distro)" "Armada os-release"

    make_detect_root "${root}"
    printf 'NAME="Ubuntu"\nID=ubuntu\n' > "${root}/etc/os-release"
    assert_equal "ubuntu" "$(DETECT_ROOT="${root}" detect_linux_distro)" "plain distro"

    pass "detect handheld and appliance distros"
}

test_appliance_install_dispatch() {
    local test_distro expected_asset expected_dest output
    for test_distro in rocknix amberelec lakka knulli arkos muos recalbox retropie; do
        case "${test_distro}" in
            rocknix|amberelec|lakka) expected_dest="/storage/zaparoo/zaparoo" ;;
            knulli) expected_dest="/userdata/system/zaparoo" ;;
            arkos) expected_dest="/home/ark/.config/zaparoo/zaparoo" ;;
            muos) expected_dest="/mnt/mmc/MUOS/zaparoo/zaparoo" ;;
            recalbox) expected_dest="/recalbox/share/system/zaparoo/zaparoo" ;;
            retropie) expected_dest="${APP_PATH}" ;;
        esac
        expected_asset="zaparoo-${test_distro}_arm64-2.21.0.tar.gz"
        output="$(
            VERSION="2.21.0"
            VERSION_TAG="v2.21.0"
            DRY_RUN=true
            detect_linux_distro() { echo "${test_distro}"; }
            detect_arch() { echo arm64; }
            id() { echo 1000; }
            install_application() { fail "${test_distro}: generic install_application called"; }
            install_service() { fail "${test_distro}: generic install_service called"; }
            install_linux_generic
        )"
        assert_contains "${output}" "${expected_asset}" "${test_distro} release asset"
        assert_contains "${output}" "Would install binary to: ${expected_dest}" \
            "${test_distro} install path"
        if [ "${test_distro}" = recalbox ]; then
            assert_contains "${output}" "Would run: ZAPAROO_APP=${expected_dest} " \
                "${test_distro} service install"
            assert_contains "${output}" "Run via SSH: /tmp/zaparoo-bin/zaparoo-start" \
                "${test_distro} manual run hint"
        elif [ "${test_distro}" = arkos ]; then
            assert_contains "${output}" "Would run: sudo ${expected_dest} -install" \
                "${test_distro} service install"
        else
            assert_contains "${output}" "Would run: ${expected_dest} -install" \
                "${test_distro} service install"
        fi
    done
    pass "dispatch appliance distros to their platform build"
}

test_recalbox_installs_from_an_executable_copy() {
    local dest="${TEST_TMP}/recalbox-share/zaparoo/zaparoo"
    local fake="${TEST_TMP}/recalbox-download/zaparoo"
    local log="${TEST_TMP}/recalbox-install.log"
    mkdir -p "$(dirname "${fake}")"
    # shellcheck disable=SC2016 # expanded by the fake binary
    printf '#!/bin/sh\necho "$0 $1 app=$ZAPAROO_APP" > %s\n' "${log}" > "${fake}"
    chmod +x "${fake}"
    (
        DRY_RUN=false
        ZAPAROO_BIN="${fake}"
        download_and_extract() { :; }
        install_appliance recalbox "Recalbox" "${dest}"
    ) >/dev/null
    assert_equal "${fake} -install app=${dest}" "$(cat "${log}")" \
        "install runs the downloaded copy and names the share binary"
    assert_equal "yes" "$([ -f "${dest}" ] && echo yes)" "binary copied to the share"
    pass "recalbox installs from an executable copy"
}

test_arkos_installs_service_through_sudo() {
    local dest="${TEST_TMP}/ark/.config/zaparoo/zaparoo"
    local fake="${TEST_TMP}/arkos-download/zaparoo"
    local log="${TEST_TMP}/arkos-install.log"
    mkdir -p "$(dirname "${fake}")"
    # shellcheck disable=SC2016 # expanded by the fake binary
    # shellcheck disable=SC2016 # expanded by the fake binary
    printf '#!/bin/sh\necho "direct $1" > %s\n' "${log}" > "${fake}"
    chmod +x "${fake}"
    (
        DRY_RUN=false
        ZAPAROO_BIN="${fake}"
        download_and_extract() { :; }
        id() { echo 1000; }
        run_privileged() { echo "sudo $*" > "${log}"; }
        install_appliance arkos "ArkOS" "${dest}"
    ) >/dev/null
    assert_equal "sudo ${dest} -install" "$(cat "${log}")" "ark installs the system service through sudo"
    (
        DRY_RUN=false
        ZAPAROO_BIN="${fake}"
        download_and_extract() { :; }
        id() { echo 0; }
        run_privileged() { echo "sudo $*" > "${log}"; }
        install_appliance arkos "ArkOS" "${dest}"
    ) >/dev/null
    assert_equal "direct -install" "$(cat "${log}")" "root installs directly"
    pass "arkos installs the service through sudo"
}

test_generic_install_stops_and_restarts_service() {
    local log="${TEST_TMP}/systemctl.log"
    local output
    : > "${log}"
    output="$(
        DRY_RUN=false
        SERVICE_ACTIVE=true
        systemctl() {
            echo "systemctl $*" >> "${log}"
            case "$*" in
                "--user is-active --quiet zaparoo.service") [ "${SERVICE_ACTIVE}" = true ] ;;
                "--user stop zaparoo.service") SERVICE_ACTIVE=false ;;
            esac
        }
        core_api_available() { return 1; }
        wait_for_core_api_down() { return 0; }
        stop_service_for_replacement
        echo "flag=${RESTART_SERVICE_ON_EXIT}"
        restart_stopped_service
        echo "flag=${RESTART_SERVICE_ON_EXIT}"
    )"
    assert_contains "$(cat "${log}")" "systemctl --user stop zaparoo.service" "service stopped before replacement"
    assert_contains "${output}" "flag=true" "restart scheduled"
    assert_contains "$(cat "${log}")" "systemctl --user start zaparoo.service" "stopped service restarted"
    assert_contains "${output}" "flag=false" "restart runs once"

    : > "${log}"
    (
        DRY_RUN=false
        systemctl() { echo "systemctl $*" >> "${log}"; return 1; }
        core_api_available() { return 1; }
        wait_for_core_api_down() { return 0; }
        stop_service_for_replacement
        restart_stopped_service
    )
    if grep -q "stop\|start" "${log}"; then
        fail "inactive service was stopped or started: $(cat "${log}")"
    fi

    if (
        DRY_RUN=false
        systemctl() { return 1; }
        core_api_available() { return 0; }
        stop_service_for_replacement
    ) >/dev/null 2>&1; then
        fail "replaced a binary under a Core running outside the service"
    fi
    pass "stop and restart the running service around a generic install"
}

test_detect_arch_32bit_userland() {
    local result root
    root="$(mktemp -d)"
    mkdir -p "${root}/lib"
    result="$(uname() { echo aarch64; }; getconf() { echo 32; }; detect_arch)"
    assert_equal "arm" "${result}" "32-bit getconf on a 64-bit kernel"
    result="$(uname() { echo aarch64; }; getconf() { echo 64; }; detect_arch)"
    assert_equal "arm64" "${result}" "64-bit getconf"
    touch "${root}/lib/ld-linux-armhf.so.3"
    result="$(uname() { echo aarch64; }; getconf() { return 1; }; DETECT_ROOT="${root}" detect_arch)"
    assert_equal "arm" "${result}" "armhf loader only, without getconf"
    touch "${root}/lib/ld-linux-aarch64.so.1"
    result="$(uname() { echo aarch64; }; getconf() { return 1; }; DETECT_ROOT="${root}" detect_arch)"
    assert_equal "arm64" "${result}" "aarch64 loader, without getconf"
    rm -rf "${root}"
    pass "pick the arm build for a 32-bit userland on a 64-bit kernel"
}

test_detect_arch_refuses_armv6() {
    local output
    if output="$(uname() { echo armv6l; }; detect_arch 2>&1)"; then
        fail "ARMv6 was accepted as ${output}"
    fi
    assert_contains "${output}" "Raspberry Pi Zero and Pi 1" "ARMv6 abort message"
    pass "refuse ARMv6 devices"
}

test_semver_comparison() {
    assert_equal "0" "$(semver_compare 2.17.0 2.17.0)" "equal stable versions"
    assert_equal "-1" "$(semver_compare 2.16.9 2.17.0)" "older stable version"
    assert_equal "1" "$(semver_compare 2.17.1 2.17.0)" "newer stable version"
    assert_equal "-1" "$(semver_compare 2.17.0-beta.2 2.17.0)" "prerelease before stable"
    assert_equal "1" "$(semver_compare 2.17.0-beta.10 2.17.0-beta.2)" "numeric prerelease order"
    assert_equal "0" "$(semver_compare 2.17.0+build.1 2.17.0+build.2)" "build metadata ignored"
    assert_equal "1" "$(semver_compare 2.10.0 2.9.0)" "numeric minor order"
    assert_equal "-1" "$(semver_compare 2.17.0 10.0.0)" "numeric major order"
    assert_equal "-1" "$(semver_compare 2.17.0-beta 2.17.0-beta.1)" "shorter prerelease first"
    assert_equal "-1" "$(semver_compare 2.17.0-1 2.17.0-beta)" "numeric before text prerelease"
    assert_equal "-1" "$(semver_compare 2.17.0-beta.2 2.17.0-rc.1)" "text prerelease order"
    assert_equal "1" "$(semver_compare 2.17.0-rc.1 2.17.0-beta.9)" "later text prerelease"
    if semver_compare 46e9fbb7-dev 2.17.0 >/dev/null 2>&1; then
        fail "non-semver development build was compared as a release"
    fi
    assert_equal "-1" "$(upgrade_relation 46e9fbb7-dev 2.17.0)" \
        "development build replacement"
    pass "compare release versions and replace development builds"
}

test_openssl_version_requirement() {
    openssl() { echo "OpenSSL 3.0.0 7 Sep 2021"; }
    openssl_version_supported || fail "OpenSSL 3.0 was rejected"
    openssl() { echo "OpenSSL 1.1.1w 11 Sep 2023"; }
    if openssl_version_supported; then
        fail "OpenSSL 1.1 was accepted"
    fi
    openssl() { echo "LibreSSL 3.3.6"; }
    if openssl_version_supported; then
        fail "LibreSSL was accepted as OpenSSL 3"
    fi
    unset -f openssl
    pass "require OpenSSL 3.0 or newer"
}

test_old_amberelec_gets_its_own_message() {
    local output
    output="$(
        MODE=install
        openssl() { echo "OpenSSL 1.1.1n 15 Mar 2022"; }
        require_command() { :; }
        detect_linux_distro() { echo amberelec; }
        uname() { echo Linux; }
        check_requirements 2>&1
    )" || true
    assert_contains "${output}" "AmberELEC prerelease" "old AmberELEC abort message"
    assert_contains "${output}" "/storage/zaparoo/zaparoo -install" "old AmberELEC manual install"
    pass "tell old AmberELEC releases to update"
}

test_decky_release_selection() {
    local metadata="${TEST_TMP}/decky-release.json"
    local output digest
    digest="$(printf 'archive' | sha256sum | awk '{ print $1 }')"
    cat > "${metadata}" <<EOF
{
  "tag_name": "v0.1.0",
  "draft": false,
  "prerelease": false,
  "assets": [{
    "name": "Zaparoo-v0.1.0.zip",
    "size": 7,
    "digest": "sha256:${digest}",
    "browser_download_url": "https://github.com/ZaparooProject/zaparoo-decky/releases/download/v0.1.0/Zaparoo-v0.1.0.zip"
  }]
}
EOF
    output="$(resolve_decky_release "${metadata}")"
    assert_contains "${output}" $'0.1.0\thttps://github.com/' "Decky release selection"

    printf '%s\n' '{"tag_name":"v0.1.0","draft":false,"prerelease":false,"assets":[]}' > "${metadata}"
    if resolve_decky_release "${metadata}" >/dev/null 2>&1; then
        fail "Decky release without package was accepted"
    fi
    pass "resolve bounded Decky release asset"
}

test_decky_archive_validation() {
    local archive="${TEST_TMP}/Zaparoo-v0.1.0.zip"
    local output="${TEST_TMP}/decky-output"
    python3 - "${archive}" <<'PY'
import json
import sys
import zipfile

with zipfile.ZipFile(sys.argv[1], "w") as archive:
    archive.writestr("Zaparoo/LICENSE", "license")
    archive.writestr("Zaparoo/README.md", "readme")
    archive.writestr("Zaparoo/dist/index.js", "export default {}")
    archive.writestr("Zaparoo/main.py", "class Plugin: pass")
    archive.writestr("Zaparoo/package.json", json.dumps({"name": "zaparoo-decky", "version": "0.1.0"}))
    archive.writestr("Zaparoo/plugin.json", json.dumps({"name": "Zaparoo", "flags": []}))
PY
    extract_decky_archive "${archive}" "${output}" "0.1.0"
    if [ ! -f "${output}/Zaparoo/dist/index.js" ]; then
        fail "valid Decky archive was not extracted"
    fi

    python3 - "${archive}" <<'PY'
import sys
import zipfile

with zipfile.ZipFile(sys.argv[1], "a") as archive:
    archive.writestr("Zaparoo/../escape", "bad")
PY
    if extract_decky_archive "${archive}" "${output}-unsafe" "0.1.0" >/dev/null 2>&1; then
        fail "unsafe Decky archive path was accepted"
    fi
    pass "validate and safely extract Decky archive"
}

test_unrecognized_binary_is_not_replaced() {
    APP_PATH="${TEST_TMP}/unrecognized/zaparoo"
    mkdir -p "$(dirname "${APP_PATH}")"
    printf 'not core' > "${APP_PATH}"
    if (install_steamos_transaction >/dev/null 2>&1); then
        fail "unrecognized existing Core path was accepted"
    fi
    assert_equal "not core" "$(cat "${APP_PATH}")" "unrecognized binary preservation"
    rm "${APP_PATH}"
    ln -s "${TEST_TMP}/missing-target" "${APP_PATH}"
    if (install_steamos_transaction >/dev/null 2>&1); then
        fail "symbolic-link Core path was accepted"
    fi
    if [ ! -L "${APP_PATH}" ]; then
        fail "symbolic-link Core path was replaced"
    fi
    pass "refuse to replace unrecognized canonical binary"
}

test_decky_requires_compatible_core() {
    local output
    output="$(
        decky_is_installed() { return 0; }
        installed_version() { echo "2.16.1"; }
        offer_decky_plugin 2>&1
    )"
    assert_contains "${output}" "requires Core 2.17.0 or newer" "Decky minimum Core version"
    output="$(
        decky_is_installed() { return 0; }
        installed_version() { echo "development-build"; }
        offer_decky_plugin 2>&1
    )"
    assert_contains "${output}" "requires Core 2.17.0 or newer" "invalid Core version"
    pass "skip Decky plugin for incompatible Core"
}

test_steamos_temporary_admin_lifecycle() {
    local password_input="${TEST_TMP}/temporary-password-input"
    local sudo_log="${TEST_TMP}/temporary-password-sudo.log"
    local output
    output="$(
        sudo() {
            printf '%s\n' "$*" >> "${sudo_log}"
            if [ "$1" = "-n" ] && [ "${2:-}" = "true" ]; then
                return 1
            fi
            if [[ " $* " == *" -S "* ]]; then
                cat >/dev/null || true
            fi
        }
        passwd() {
            if [ "$1" = "-S" ]; then
                echo "deck NP 2026-01-01 0 99999 7 -1"
                return
            fi
            cat > "${password_input}"
        }
        id() {
            case "$1" in
                -un) echo deck ;;
                *) command id "$@" ;;
            esac
        }
        prompt_yes_no() { echo y; }

        STEAMOS_ADMIN_DECLINED=false
        STEAMOS_TEMP_PASSWORD_SET=false
        STEAMOS_ADMIN_USER=""
        ensure_steamos_admin
        printf 'password_set=%s\n' "${STEAMOS_TEMP_PASSWORD_SET}"
        cleanup_steamos_admin
        printf 'password_removed=%s\n' "${STEAMOS_TEMP_PASSWORD_SET}"
    )"

    assert_contains "${output}" "password_set=true" "temporary password setup"
    assert_contains "${output}" "password_removed=false" "temporary password cleanup"
    assert_equal $'Zaparoo!\nZaparoo!' "$(cat "${password_input}")" "recoverable temporary password"
    assert_contains "$(cat "${sudo_log}")" "passwd -d deck" "temporary password removal"
    pass "set and remove recoverable SteamOS admin password"
}

test_gui_admin_password_is_reused_without_timestamp() {
    local sudo_input="${TEST_TMP}/gui-sudo-input"
    local sudo_log="${TEST_TMP}/gui-sudo.log"

    (
        zenity() { echo "existing-password"; }
        sudo() {
            printf '%s\n' "$*" >> "${sudo_log}"
            if [[ " $* " == *" -S "* ]]; then
                cat >> "${sudo_input}"
            fi
        }
        detect_linux_distro() { echo steamos; }

        STEAMOS_ADMIN_PASSWORD=""
        validate_gui_admin_password
        run_privileged echo protected
    )

    assert_contains "$(cat "${sudo_log}")" "-S -p  echo protected" \
        "GUI privileged command password reuse"
    assert_equal $'existing-password\nexisting-password' "$(cat "${sudo_input}")" \
        "GUI password input"
    pass "reuse GUI admin password without sudo timestamp"
}

test_steamos_admin_decline_is_remembered() {
    local password_log="${TEST_TMP}/declined-password.log"
    local output
    output="$(
        sudo() {
            if [ "$1" = "-n" ] && [ "${2:-}" = "true" ]; then
                return 1
            fi
            return 0
        }
        passwd() {
            if [ "$1" = "-S" ]; then
                echo "deck NP 2026-01-01 0 99999 7 -1"
            else
                printf 'changed\n' >> "${password_log}"
            fi
        }
        id() { echo deck; }
        prompt_yes_no() { echo n; }

        STEAMOS_ADMIN_DECLINED=false
        STEAMOS_TEMP_PASSWORD_SET=false
        if ensure_steamos_admin; then
            echo "unexpected-success"
        fi
        if ensure_steamos_admin; then
            echo "unexpected-repeat-success"
        fi
        printf 'declined=%s\n' "${STEAMOS_ADMIN_DECLINED}"
    )"

    assert_contains "${output}" "declined=true" "admin decline state"
    if [ -e "${password_log}" ]; then
        fail "declined admin access changed the password"
    fi
    pass "remember declined SteamOS admin access"
}

test_install_hardware_accepts_installed_binary() {
    local installed_binary="${TEST_TMP}/installed/zaparoo"
    local output
    output="$(
        unset ZAPAROO_BIN
        prompt_yes_no() { echo y; }
        sudo() { printf '%s\n' "$*"; }
        install_hardware "${installed_binary}"
    )"
    assert_contains "${output}" "${installed_binary} -install hardware" \
        "installed binary hardware setup"
    pass "use installed binary for hardware setup"
}

test_status_does_not_mutate_selected_version() {
    local output
    VERSION="selected-version"
    output="$(
        installed_version() { echo "2.17.0"; }
        systemctl() { return 1; }
        verify_core_api() { return 0; }
        APP_PATH="${TEST_TMP}/missing-status-binary"
        status_steamos
        printf 'version=%s\n' "${VERSION}"
    )"
    assert_contains "${output}" "version=selected-version" "status VERSION preservation"
    pass "keep status checks independent of selected version"
}

test_muos_extracts_without_tar_gzip() {
    local fixture="${TEST_TMP}/muos-archive"
    mkdir -p "${fixture}/src"
    printf 'binary' > "${fixture}/src/zaparoo"
    tar -czf "${fixture}/zaparoo.tar.gz" -C "${fixture}/src" zaparoo
    local output
    output="$(
        curl() {
            local output_path=""
            while [ $# -gt 0 ]; do
                if [ "$1" = "-o" ]; then
                    output_path="$2"
                    shift 2
                else
                    shift
                fi
            done
            cp "${fixture}/zaparoo.tar.gz" "${output_path}"
        }
        verify_file_checksum() { return 0; }
        # BusyBox tar on muOS has no gzip support.
        tar() {
            case "$1" in
                *z*) return 1 ;;
            esac
            command tar "$@"
        }
        detect_arch() { echo arm64; }
        VERSION="2.21.0"
        VERSION_TAG="v2.21.0"
        DRY_RUN=false
        TMP_DIR="${fixture}/tmp"
        mkdir -p "${TMP_DIR}"
        download_and_extract muos >/dev/null 2>&1
        cat "${ZAPAROO_BIN}"
    )"
    assert_equal "binary" "${output}" "muOS archive extraction"
    pass "extract muOS archives without tar gzip support"
}

test_batocera_package_checksum() {
    local pacman_log="${TEST_TMP}/batocera-pacman.log"
    if (
        pacman() {
            if [ "${1:-}" = "-Q" ]; then
                return 0
            fi
            printf '%s\n' "$*" >> "${pacman_log}"
        }
        curl() {
            local output_path=""
            while [ $# -gt 0 ]; do
                if [ "$1" = "-o" ]; then
                    output_path="$2"
                    shift 2
                else
                    shift
                fi
            done
            printf 'tampered package' > "${output_path}"
        }
        signed_checksum_for() {
            printf '%064d\n' 0
        }
        VERSION="2.17.0"
        VERSION_TAG="v2.17.0"
        DRY_RUN=false
        TMP_DIR="${TEST_TMP}/batocera-package"
        mkdir -p "${TMP_DIR}"
        install_batocera
    ) >/dev/null 2>&1; then
        fail "Batocera accepted a package with the wrong checksum"
    fi
    if [ -e "${pacman_log}" ]; then
        fail "Batocera installed a package before checksum verification"
    fi
    pass "verify Batocera package before installation"
}

test_failed_install_removes_integration() {
    local fake_bin="${TEST_TMP}/bin-rollback"
    local rollback_log="${TEST_TMP}/rollback.log"
    mkdir -p "${fake_bin}" "${TEST_TMP}/install"
    cat > "${fake_bin}/systemctl" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
    chmod +x "${fake_bin}/systemctl"

    APP_PATH="${TEST_TMP}/install/zaparoo"
    cat > "${APP_PATH}" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' "$*" >> "${ROLLBACK_LOG}"
EOF
    chmod +x "${APP_PATH}"
    export ROLLBACK_LOG="${rollback_log}"
    PATH="${fake_bin}:${PATH}" rollback_steamos_transaction "" "${TEST_TMP}/missing-backup" >/dev/null 2>&1
    if [ -e "${APP_PATH}" ]; then
        fail "failed installation binary was not removed"
    fi
    local rollback_actions
    rollback_actions="$(cat "${rollback_log}")"
    assert_contains "${rollback_actions}" "-uninstall service" "service rollback"
    assert_contains "${rollback_actions}" "-uninstall steam-runtime" "Steam Runtime rollback"
    assert_contains "${rollback_actions}" "-uninstall desktop" "desktop rollback"
    assert_contains "${rollback_actions}" "-uninstall application" "application rollback"
    unset ROLLBACK_LOG
    pass "remove integration after failed fresh installation"
}

# Stands in for the macOS tools install_macos uses. State lives in files under
# MAC_STATE so command substitutions see the same app and process state.
setup_mac_fakes() {
    MAC_STATE="$1"
    MAC_APPS_DIR="${MAC_STATE}/Applications"
    MAC_LOG="${MAC_STATE}/calls.log"
    mkdir -p "${MAC_APPS_DIR}"
    : > "${MAC_LOG}"
    FAKE_TEAM="LYZZF7F2CZ"
    FAKE_BUNDLE_ID="org.zaparoo.core"
    FAKE_SPCTL_RC=0
    FAKE_QUIT_STOPS=true
    uname() { echo Darwin; }
    sleep() { :; }
    curl() {
        local output_path=""
        printf 'curl %s\n' "$*" >> "${MAC_LOG}"
        while [ $# -gt 0 ]; do
            if [ "$1" = "-o" ]; then
                output_path="$2"
                shift 2
            else
                shift
            fi
        done
        if [ -n "${output_path}" ]; then
            printf 'zip archive' > "${output_path}"
        fi
    }
    ditto() {
        printf 'ditto %s\n' "$*" >> "${MAC_LOG}"
        if [ "$1" = "-x" ]; then
            make_fake_mac_app "$4/Zaparoo Core.app" new "${FAKE_BUNDLE_ID}" 2.23.0
            return 0
        fi
        cp -R "$1" "$2"
    }
    codesign() {
        printf 'codesign %s\n' "$*" >> "${MAC_LOG}"
        case "$1" in
            --verify) return 0 ;;
            -dv) printf 'Identifier=org.zaparoo.core\nTeamIdentifier=%s\n' "${FAKE_TEAM}" >&2 ;;
        esac
    }
    spctl() {
        printf 'spctl %s\n' "$*" >> "${MAC_LOG}"
        return "${FAKE_SPCTL_RC}"
    }
    defaults() {
        cat "$2.$3" 2>/dev/null
    }
    osascript() {
        printf 'osascript %s\n' "$*" >> "${MAC_LOG}"
        if [ "${FAKE_QUIT_STOPS}" = true ]; then
            rm -f "${MAC_STATE}/running"
        fi
    }
    ps() {
        printf '  99 /Users/dev/zaparoo/Zaparoo Core.app/Contents/MacOS/Zaparoo Core\n'
        if [ -e "${MAC_STATE}/running" ]; then
            printf '  123 %s/Zaparoo Core.app/Contents/MacOS/Zaparoo Core\n' "${MAC_APPS_DIR}"
        fi
    }
    kill() {
        printf 'kill %s\n' "$*" >> "${MAC_LOG}"
        rm -f "${MAC_STATE}/running"
    }
    open() {
        printf 'open %s\n' "$*" >> "${MAC_LOG}"
    }
}

make_fake_mac_app() {
    local app="$1"
    mkdir -p "${app}/Contents/MacOS"
    printf '%s' "$2" > "${app}/Contents/MacOS/marker"
    printf '%s\n' "$3" > "${app}/Contents/Info.CFBundleIdentifier"
    printf '%s\n' "$4" > "${app}/Contents/Info.CFBundleShortVersionString"
}

test_macos_requirements_skip_openssl_and_sha256sum() {
    local output
    output="$(
        MODE=install
        uname() { echo Darwin; }
        openssl() { echo "LibreSSL 3.3.6"; }
        curl() { :; }
        ditto() { :; }
        codesign() { :; }
        spctl() { :; }
        osascript() { :; }
        open() { :; }
        defaults() { :; }
        check_requirements 2>&1
    )" || fail "macOS requirements demanded OpenSSL 3 or sha256sum: ${output}"
    assert_contains "${output}" "All requirements met" "macOS requirements"
    if output="$(
        MODE=install
        # A PATH with nothing on it hides the host's own spctl, so only the
        # stubs exist.
        # shellcheck disable=SC2123 # Emptying the search path is the point.
        PATH=/nonexistent
        uname() { echo Darwin; }
        curl() { :; }
        ditto() { :; }
        codesign() { :; }
        osascript() { :; }
        open() { :; }
        defaults() { :; }
        check_requirements 2>&1
    )"; then
        fail "macOS requirements passed without spctl"
    fi
    assert_contains "${output}" "spctl is required" "missing spctl message"
    if output="$(
        MODE=install
        uname() { echo Linux; }
        detect_linux_distro() { echo generic; }
        openssl() { echo "LibreSSL 3.3.6"; }
        curl() { :; }
        check_requirements 2>&1
    )"; then
        fail "Linux requirements passed without OpenSSL 3"
    fi
    assert_contains "${output}" "OpenSSL 3.0 or newer is required" "Linux OpenSSL requirement"
    pass "require Apple tools, not OpenSSL 3 or sha256sum, on macOS"
}

test_sha256_of_falls_back_to_shasum() {
    local fake_bin="${TEST_TMP}/bin-shasum"
    local output
    mkdir -p "${fake_bin}"
    ln -sf "$(command -v awk)" "${fake_bin}/awk"
    cat > "${fake_bin}/shasum" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" > "${SHASUM_LOG}"
printf 'abc123  %s\n' "$3"
EOF
    chmod +x "${fake_bin}/shasum"
    output="$(PATH="${fake_bin}"; SHASUM_LOG="${TEST_TMP}/shasum.log" sha256_of /some/file)"
    assert_equal "abc123" "${output}" "shasum fallback digest"
    assert_equal "-a 256 /some/file" "$(cat "${TEST_TMP}/shasum.log")" "shasum algorithm"
    printf 'hello' > "${TEST_TMP}/sha-input"
    assert_equal "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" \
        "$(sha256_of "${TEST_TMP}/sha-input")" "sha256sum digest"
    pass "hash with shasum when sha256sum is missing"
}

test_macos_resolve_version_without_openssl3() {
    local fixture_dir="${TEST_TMP}/fixtures-mac-resolve"
    local fake_bin="${TEST_TMP}/bin-mac-resolve"
    local curl_log="${TEST_TMP}/mac-resolve-curl.log"
    local output
    make_metadata_fakes "${fixture_dir}" "${fake_bin}"
    printf 'archive checksums\n' > "${fixture_dir}/checksums.txt"
    printf 'signature' > "${fixture_dir}/checksums.txt.sig"
    printf '{\n  "tag_name": "v2.23.0"\n}\n' > "${fixture_dir}/release.json"
    export FIXTURE_DIR="${fixture_dir}"

    : > "${curl_log}"
    output="$(
        PATH="${fake_bin}:${PATH}"
        uname() { echo Darwin; }
        openssl() { echo "LibreSSL 3.3.6"; }
        curl() { printf '%s\n' "$*" >> "${curl_log}"; command curl "$@"; }
        TMP_DIR=""
        CHANNEL="stable"
        ZAPAROO_VERSION=""
        resolve_version
        printf 'version=%s checksums=[%s]\n' "${VERSION}" "${SIGNED_CHECKSUMS}"
    )" || fail "macOS without OpenSSL 3 could not resolve a version"
    assert_contains "${output}" "version=2.23.0 checksums=[]" "macOS resolved version"
    assert_contains "${output}" "code signature and notarization will be verified" "macOS fallback notice"
    if grep -q checksums "${curl_log}"; then
        fail "macOS without OpenSSL 3 downloaded checksums: $(cat "${curl_log}")"
    fi

    : > "${curl_log}"
    output="$(
        PATH="${fake_bin}:${PATH}"
        uname() { echo Darwin; }
        openssl() {
            case "$1" in
                (version) echo "OpenSSL 3.4.0 22 Oct 2024" ;;
                (pkeyutl) printf 'pkeyutl\n' >> "${curl_log}" ;;
            esac
        }
        curl() { printf '%s\n' "$*" >> "${curl_log}"; command curl "$@"; }
        TMP_DIR=""
        CHANNEL="stable"
        ZAPAROO_VERSION=""
        resolve_version >/dev/null
        printf 'checksums=%s\n' "${SIGNED_CHECKSUMS}"
    )" || fail "macOS with OpenSSL 3 could not resolve a version"
    assert_contains "${output}" "checksums=/" "macOS signed checksums path"
    assert_contains "$(cat "${curl_log}")" "checksums.txt.sig" "macOS signature download"
    assert_contains "$(cat "${curl_log}")" "pkeyutl" "macOS signature verification"

    if (
        PATH="${fake_bin}:${PATH}"
        uname() { echo Darwin; }
        openssl() {
            case "$1" in
                version) echo "OpenSSL 3.4.0 22 Oct 2024" ;;
                *) return 1 ;;
            esac
        }
        TMP_DIR=""
        CHANNEL="stable"
        resolve_version
    ) >/dev/null 2>&1; then
        fail "macOS with OpenSSL 3 accepted a bad checksum signature"
    fi

    if output="$(
        PATH="${fake_bin}:${PATH}"
        uname() { echo Linux; }
        openssl() {
            case "$1" in
                (version) echo "LibreSSL 3.3.6" ;;
                (*) return 1 ;;
            esac
        }
        TMP_DIR=""
        CHANNEL="stable"
        resolve_version 2>&1
    )"; then
        fail "Linux skipped signed checksum verification without OpenSSL 3"
    fi
    assert_contains "${output}" "signature verification failed" "Linux signature failure"
    unset FIXTURE_DIR
    pass "skip signed checksums only on macOS without OpenSSL 3"
}

test_macos_app_target_trims_trailing_slashes() {
    local got
    got="$(MAC_APPS_DIR="/Applications//"; mac_app_target)"
    assert_equal "/Applications/${MAC_APP_NAME}" "${got}" "trailing slashes trimmed"
    got="$(MAC_APPS_DIR="/Applications"; mac_app_target)"
    assert_equal "/Applications/${MAC_APP_NAME}" "${got}" "plain directory unchanged"
    got="$(MAC_APPS_DIR="/"; mac_app_target)"
    assert_equal "/${MAC_APP_NAME}" "${got}" "root directory"
}

test_macos_replace_restores_an_interrupted_install() {
    local dir="${TEST_TMP}/mac-interrupted"
    local target="${dir}/Zaparoo Core.app"
    make_fake_mac_app "${target}.old" old org.zaparoo.core 2.22.0
    if (
        ditto() { return 1; }
        mac_replace_app "${dir}/source.app" "${target}"
    ) >/dev/null 2>&1; then
        fail "macOS replace succeeded with a failing copy"
    fi
    assert_equal "old" "$(cat "${target}/Contents/MacOS/marker")" "previous app restored from .old"
    if [ -e "${target}.old" ]; then
        fail "macOS replace left the previous app at .old"
    fi
}

test_macos_install_replaces_verified_app() {
    local state="${TEST_TMP}/mac-install"
    local output target log
    output="$(
        setup_mac_fakes "${state}"
        target="${MAC_APPS_DIR}/Zaparoo Core.app"
        make_fake_mac_app "${target}" old org.zaparoo.core 2.22.0
        make_fake_mac_app "${state}/dev/Zaparoo Core.app" dev org.zaparoo.core 0.0.0
        touch "${state}/running"
        printf 'zip archive' > "${state}/zip"
        TMP_DIR="${state}/tmp"
        mkdir -p "${TMP_DIR}"
        SIGNED_CHECKSUMS="${state}/checksums.txt"
        printf '%s  zaparoo-macapp_universal-2.23.0.zip\n' "$(sha256_of "${state}/zip")" > "${SIGNED_CHECKSUMS}"
        VERSION="2.23.0"
        VERSION_TAG="v2.23.0"
        DRY_RUN=false
        install_macos 2>&1
    )" || fail "macOS install failed: ${output}"
    target="${state}/Applications/Zaparoo Core.app"
    log="$(cat "${state}/calls.log")"
    assert_equal "new" "$(cat "${target}/Contents/MacOS/marker")" "installed app replaced"
    assert_equal "dev" "$(cat "${state}/dev/Zaparoo Core.app/Contents/MacOS/marker")" "development copy untouched"
    if [ -e "${target}.old" ] || [ -e "${target}.new" ]; then
        fail "macOS install left staging bundles behind"
    fi
    assert_contains "${output}" "Updating Zaparoo Core 2.22.0 to 2.23.0" "version report"
    assert_contains "${log}" "/download/v2.23.0/zaparoo-macapp_universal-2.23.0.zip" "download URL"
    assert_contains "${log}" "codesign --verify --deep --strict" "strict signature check"
    assert_contains "${log}" "spctl -a -t exec" "Gatekeeper check"
    assert_contains "${log}" 'tell application id "org.zaparoo.core" to quit' "graceful quit"
    assert_contains "${log}" "open ${target}" "app opened"
    if grep -q '^kill' "${state}/calls.log"; then
        fail "macOS install killed an app that quit"
    fi
    local verified_line replaced_line quit_line
    verified_line="$(grep -n '^spctl' "${state}/calls.log" | cut -d: -f1)"
    quit_line="$(grep -n '^osascript' "${state}/calls.log" | cut -d: -f1)"
    replaced_line="$(grep -n "^ditto .*Zaparoo Core.app.new" "${state}/calls.log" | cut -d: -f1)"
    if [ "${verified_line}" -gt "${quit_line}" ] || [ "${quit_line}" -gt "${replaced_line}" ]; then
        fail "macOS install touched the installed app before verification: ${log}"
    fi
    if (
        setup_mac_fakes "${state}-tampered"
        TMP_DIR="${state}-tampered/tmp"
        mkdir -p "${TMP_DIR}"
        SIGNED_CHECKSUMS="${state}-tampered/checksums.txt"
        printf '%064d  zaparoo-macapp_universal-2.23.0.zip\n' 0 > "${SIGNED_CHECKSUMS}"
        VERSION="2.23.0"
        VERSION_TAG="v2.23.0"
        DRY_RUN=false
        install_macos
    ) >/dev/null 2>&1; then
        fail "macOS install accepted an archive with the wrong checksum"
    fi
    if grep -q '^ditto' "${state}-tampered/calls.log"; then
        fail "macOS install extracted an archive that failed its checksum"
    fi
    pass "install a verified macOS app over the old one"
}

test_macos_install_kills_only_the_target_app() {
    local state="${TEST_TMP}/mac-kill"
    local output
    output="$(
        setup_mac_fakes "${state}"
        FAKE_QUIT_STOPS=false
        make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.23.0
        touch "${state}/running"
        TMP_DIR="${state}/tmp"
        mkdir -p "${TMP_DIR}"
        SIGNED_CHECKSUMS=""
        VERSION="2.23.0"
        VERSION_TAG="v2.23.0"
        DRY_RUN=false
        install_macos 2>&1
    )" || fail "macOS install failed: ${output}"
    assert_contains "$(cat "${state}/calls.log")" "kill 123" "stuck app killed"
    if grep -q 'kill.*99' "${state}/calls.log"; then
        fail "macOS install killed a development copy outside the target bundle"
    fi
    assert_contains "${output}" "Replacing installed Zaparoo Core 2.23.0 with 2.23.0" "reinstall report"
    pass "stop only the target bundle's processes when quit hangs"
}

test_macos_install_rejects_bad_signatures() {
    local state case_name
    for case_name in team spctl bundle downgrade; do
        state="${TEST_TMP}/mac-reject-${case_name}"
        if (
            setup_mac_fakes "${state}"
            case "${case_name}" in
                team) FAKE_TEAM="AAAAAAAAAA" ;;
                spctl) FAKE_SPCTL_RC=3 ;;
                bundle) FAKE_BUNDLE_ID="com.example.other" ;;
            esac
            if [ "${case_name}" = downgrade ]; then
                make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.24.0
            else
                make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.22.0
            fi
            touch "${state}/running"
            TMP_DIR="${state}/tmp"
            mkdir -p "${TMP_DIR}"
            SIGNED_CHECKSUMS=""
            VERSION="2.23.0"
            VERSION_TAG="v2.23.0"
            DRY_RUN=false
            install_macos
        ) >/dev/null 2>&1; then
            fail "macOS install accepted a ${case_name} failure"
        fi
        assert_equal "old" "$(cat "${state}/Applications/Zaparoo Core.app/Contents/MacOS/marker")" \
            "${case_name} failure left the installed app"
        if grep -Eq '^(osascript|kill|open)|\.app\.new' "${state}/calls.log"; then
            fail "${case_name} failure touched the running app: $(cat "${state}/calls.log")"
        fi
    done
    pass "refuse a wrong team, bundle ID, Gatekeeper rejection or downgrade"
}

test_macos_dry_run_changes_nothing() {
    local state="${TEST_TMP}/mac-dry-run"
    local output
    output="$(
        setup_mac_fakes "${state}"
        make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.22.0
        touch "${state}/running"
        VERSION="2.23.0"
        VERSION_TAG="v2.23.0"
        DRY_RUN=true
        install_macos 2>&1
        uninstall_macos 2>&1
    )" || fail "macOS dry run failed: ${output}"
    assert_contains "${output}" "[DRY-RUN] Would install to:" "dry-run install report"
    assert_contains "${output}" "[DRY-RUN] Would remove:" "dry-run uninstall report"
    assert_equal "" "$(cat "${state}/calls.log")" "dry-run tool calls"
    assert_equal "old" "$(cat "${state}/Applications/Zaparoo Core.app/Contents/MacOS/marker")" "dry-run app"
    pass "change nothing in a macOS dry run"
}

test_macos_uninstall_keeps_user_data() {
    local state="${TEST_TMP}/mac-uninstall"
    local data_dir="${HOME}/Library/Application Support/zaparoo"
    local output
    mkdir -p "${data_dir}"
    printf 'db' > "${data_dir}/user.db"
    output="$(
        setup_mac_fakes "${state}"
        make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.22.0
        mkdir -p "${MAC_APPS_DIR}/Other.app"
        touch "${state}/running"
        DRY_RUN=false
        unset XDG_DATA_HOME XDG_CONFIG_HOME
        uninstall_macos 2>&1
    )" || fail "macOS uninstall failed: ${output}"
    if [ -e "${state}/Applications/Zaparoo Core.app" ]; then
        fail "macOS uninstall left the app bundle"
    fi
    [ -d "${state}/Applications/Other.app" ] || fail "macOS uninstall removed another app"
    [ -f "${data_dir}/user.db" ] || fail "macOS uninstall removed user data"
    assert_contains "$(cat "${state}/calls.log")" "osascript" "running app quit before removal"
    assert_contains "${output}" "user data in ${data_dir} was kept" "kept data report"
    pass "remove only the macOS app bundle on uninstall"
}

test_macos_status_report() {
    local state="${TEST_TMP}/mac-status"
    local output
    output="$(
        setup_mac_fakes "${state}"
        make_fake_mac_app "${MAC_APPS_DIR}/Zaparoo Core.app" old org.zaparoo.core 2.22.0
        touch "${state}/running"
        curl() { printf '{"status":"ok"}\n'; }
        status_macos 2>&1
    )" || fail "macOS status failed: ${output}"
    assert_contains "${output}" "App: ${state}/Applications/Zaparoo Core.app" "status path"
    assert_contains "${output}" "Installed version: 2.22.0" "status version"
    assert_contains "${output}" "Running: yes" "status running"
    assert_contains "${output}" "API health: ok" "status health"
    if output="$(
        setup_mac_fakes "${state}-missing"
        curl() { return 7; }
        status_macos 2>&1
    )"; then
        fail "macOS status reported success without an app or API"
    fi
    assert_contains "${output}" "Installed version: not installed" "status missing app"
    assert_contains "${output}" "Running: no" "status not running"
    assert_contains "${output}" "API health: unavailable" "status missing API"
    pass "report macOS app, process and API status"
}

test_main_routes_macos_modes() {
    local mode output
    for mode in install status uninstall repair; do
        output="$(
            uname() { echo Darwin; }
            check_requirements() { :; }
            resolve_version() { echo "called resolve_version"; VERSION=2.23.0; }
            install_macos() { echo "called install_macos"; }
            status_macos() { echo "called status_macos"; }
            uninstall_macos() { echo "called uninstall_macos"; }
            install_linux_generic() { echo "called install_linux_generic"; }
            main "${mode}" 2>&1
        )" || true
        case "${mode}" in
            install)
                assert_contains "${output}" "called resolve_version" "macOS install resolves a version"
                assert_contains "${output}" "called install_macos" "macOS install route"
                assert_contains "${output}" "runs from the menu bar" "macOS quick start"
                if [[ "${output}" == *"zaparoo -help"* ]]; then
                    fail "macOS quick start told users to run zaparoo"
                fi
                ;;
            repair)
                assert_contains "${output}" "supported only on SteamOS" "macOS repair refusal"
                ;;
            *)
                assert_contains "${output}" "called ${mode}_macos" "macOS ${mode} route"
                ;;
        esac
        if [ "${mode}" != install ] && [[ "${output}" == *"called install_macos"* ]]; then
            fail "macOS ${mode} fell through to install"
        fi
    done
    pass "route macOS install, status, uninstall and repair"
}

test_parse_modes_and_channel
test_stdin_execution
test_inherited_tmp_dir_is_preserved
test_update_mode_is_rejected
test_dry_run_prompts_accept
test_signed_release_selection
test_invalid_release_metadata
test_core_health_response
test_verify_core_api_waits_out_a_reported_startup
test_verify_core_api_gives_up_on_a_reported_failure
test_verify_core_api_still_gives_up_on_an_unusable_service
test_api_identity_fields_are_literal
test_repair_requires_existing_install
test_steamos_asset_name
test_linux_distro_asset_name
test_detect_handheld_and_appliance_distros
test_appliance_install_dispatch
test_generic_install_stops_and_restarts_service
test_detect_arch_32bit_userland
test_detect_arch_refuses_armv6
test_semver_comparison
test_openssl_version_requirement
test_old_amberelec_gets_its_own_message
test_recalbox_installs_from_an_executable_copy
test_arkos_installs_service_through_sudo
test_decky_release_selection
test_decky_archive_validation
test_unrecognized_binary_is_not_replaced
test_decky_requires_compatible_core
test_steamos_temporary_admin_lifecycle
test_gui_admin_password_is_reused_without_timestamp
test_steamos_admin_decline_is_remembered
test_install_hardware_accepts_installed_binary
test_status_does_not_mutate_selected_version
test_muos_extracts_without_tar_gzip
test_batocera_package_checksum
test_failed_install_removes_integration

test_macos_requirements_skip_openssl_and_sha256sum
test_sha256_of_falls_back_to_shasum
test_macos_resolve_version_without_openssl3
test_macos_app_target_trims_trailing_slashes
test_macos_replace_restores_an_interrupted_install
test_macos_install_replaces_verified_app
test_macos_install_kills_only_the_target_app
test_macos_install_rejects_bad_signatures
test_macos_dry_run_changes_nothing
test_macos_uninstall_keeps_user_data
test_macos_status_report
test_main_routes_macos_modes

printf '1..%d\n' "${TESTS_RUN}"
