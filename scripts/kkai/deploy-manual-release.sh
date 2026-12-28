#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
set -Eeuo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
readonly ROOT
readonly CONTRACT="${ROOT}/scripts/kkai/manual-deployment-contract.env"

die() {
  echo "deploy-manual-release: $*" >&2
  exit 1
}

require_single_exact_line() {
  local output=$1
  local key=$2
  local expected=$3
  local error_message=$4
  local key_count exact_count

  # These protocol keys are fixed, regex-safe names. Reject duplicate or
  # conflicting values before any archive upload or candidate mutation.
  key_count="$(grep -Ec "^${key}=" <<<"${output}" || true)"
  exact_count="$(grep -Fxc -- "${expected}" <<<"${output}" || true)"
  [[ "${key_count}" -eq 1 && "${exact_count}" -eq 1 ]] || die "${error_message}"
}

valid_ipv4() {
  local address=$1 octet
  local -a octets

  IFS=. read -r -a octets <<<"${address}"
  (( ${#octets[@]} == 4 )) || return 1
  for octet in "${octets[@]}"; do
    [[ "${octet}" =~ ^[0-9]{1,3}$ ]] || return 1
    (( 10#${octet} <= 255 )) || return 1
  done
  [[ "${address}" != 0.0.0.0 ]]
}

valid_tunnel_target() {
  local target=$1 address port

  [[ "${target}" == *:* ]] || return 1
  address=${target%:*}
  port=${target##*:}
  valid_ipv4 "${address}" || return 1
  [[ "${port}" =~ ^[1-9][0-9]{0,4}$ ]] || return 1
  (( 10#${port} <= 65535 ))
}

stage_validation_error=''

validate_stage_output() {
  local output=$1
  local expected_version=$2
  local expected_frontend_mode=$3
  local expected_recovery_mode=${4:-}
  local stage_result_count stage_version_count exact_stage_result_count exact_stage_version_count
  local stage_slot_count stage_tunnel_count stage_expires_count stage_frontend_mode_count
  local exact_stage_frontend_mode_count
  local stage_slot stage_tunnel stage_expires stage_tunnel_value

  stage_validation_error=''
  stage_result_count="$(grep -Ec '^KKAI_CANDIDATE_STAGE_RESULT=' <<<"${output}" || true)"
  exact_stage_result_count="$(grep -Fxc -- 'KKAI_CANDIDATE_STAGE_RESULT=staged' <<<"${output}" || true)"
  if [[ "${stage_result_count}" -ne 1 || "${exact_stage_result_count}" -ne 1 ]]; then
    stage_validation_error='candidate stage did not report KKAI_CANDIDATE_STAGE_RESULT=staged exactly once'
    return 1
  fi

  stage_version_count="$(grep -Ec '^KKAI_CANDIDATE_VERSION=' <<<"${output}" || true)"
  exact_stage_version_count="$(grep -Fxc -- "KKAI_CANDIDATE_VERSION=${expected_version}" <<<"${output}" || true)"
  if [[ "${stage_version_count}" -ne 1 || "${exact_stage_version_count}" -ne 1 ]]; then
    stage_validation_error="candidate stage did not report KKAI_CANDIDATE_VERSION=${expected_version} exactly once"
    return 1
  fi

  stage_slot_count="$(grep -Ec '^KKAI_CANDIDATE_SLOT=' <<<"${output}" || true)"
  stage_slot="$(grep -E '^KKAI_CANDIDATE_SLOT=' <<<"${output}" || true)"
  if [[ "${stage_slot_count}" -ne 1 || ! "${stage_slot}" =~ ^KKAI_CANDIDATE_SLOT=(blue|green)$ ]]; then
    stage_validation_error='candidate stage did not report a valid KKAI_CANDIDATE_SLOT exactly once'
    return 1
  fi

  stage_tunnel_count="$(grep -Ec '^KKAI_CANDIDATE_TUNNEL_TARGET=' <<<"${output}" || true)"
  stage_tunnel="$(grep -E '^KKAI_CANDIDATE_TUNNEL_TARGET=' <<<"${output}" || true)"
  stage_tunnel_value=${stage_tunnel#KKAI_CANDIDATE_TUNNEL_TARGET=}
  if [[ "${stage_tunnel_count}" -ne 1 ]] || ! valid_tunnel_target "${stage_tunnel_value}"; then
    stage_validation_error='candidate stage did not report a valid KKAI_CANDIDATE_TUNNEL_TARGET exactly once'
    return 1
  fi

  stage_expires_count="$(grep -Ec '^KKAI_CANDIDATE_EXPIRES_AT=' <<<"${output}" || true)"
  stage_expires="$(grep -E '^KKAI_CANDIDATE_EXPIRES_AT=' <<<"${output}" || true)"
  if [[ "${stage_expires_count}" -ne 1 || ! "${stage_expires}" =~ ^KKAI_CANDIDATE_EXPIRES_AT=[1-9][0-9]*$ ]]; then
    stage_validation_error='candidate stage did not report a valid KKAI_CANDIDATE_EXPIRES_AT exactly once'
    return 1
  fi

  stage_frontend_mode_count="$(grep -Ec '^KKAI_CANDIDATE_FRONTEND_MODE=' <<<"${output}" || true)"
  exact_stage_frontend_mode_count="$(grep -Fxc -- "KKAI_CANDIDATE_FRONTEND_MODE=${expected_frontend_mode}" <<<"${output}" || true)"
  if [[ "${stage_frontend_mode_count}" -ne 1 || "${exact_stage_frontend_mode_count}" -ne 1 ]]; then
    stage_validation_error="candidate stage did not report KKAI_CANDIDATE_FRONTEND_MODE=${expected_frontend_mode} exactly once"
    return 1
  fi
  if [[ -n ${skydive_admission} ]]; then
    if [[ $(grep -Ec '^KKAI_CANDIDATE_SKYDIVE_ADMISSION=' <<<"${output}" || true) != 1 ]] ||
      ! grep -Fxq "KKAI_CANDIDATE_SKYDIVE_ADMISSION=${skydive_admission}" <<<"${output}"; then
      stage_validation_error='candidate Skydive admission differs from the request'
      return 1
    fi
  fi
  if [[ -n ${expected_recovery_mode} ]]; then
    local recovery_count exact_recovery_count
    recovery_count="$(grep -Ec '^KKAI_CANDIDATE_MEMBERSHIP_BILLING_RECOVERY_MODE=' <<<"${output}" || true)"
    exact_recovery_count="$(grep -Fxc -- "KKAI_CANDIDATE_MEMBERSHIP_BILLING_RECOVERY_MODE=${expected_recovery_mode}" <<<"${output}" || true)"
    if [[ ${recovery_count} -ne 1 || ${exact_recovery_count} -ne 1 ]]; then
      stage_validation_error="candidate stage did not report KKAI_CANDIDATE_MEMBERSHIP_BILLING_RECOVERY_MODE=${expected_recovery_mode} exactly once"
      return 1
    fi
  fi
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
    return
  fi
  shasum -a 256 "$1" | awk '{print $1}'
}

[[ $# -ge 2 && ( $1 == --stage || $1 == --stage-online || $1 == --stage-rc49 || $1 == --stage-video-media-metadata ) ]] ||
  die "usage: deploy-manual-release.sh --stage METADATA.json | --stage-online METADATA.json | --stage-rc49 METADATA.json | --stage-video-media-metadata METADATA.json [--tenant-routing-enabled true|false] [--membership-billing-recovery-mode off|observe|apply|paused] [--skydive-admission POLICY]"
stage_online=false
stage_rc49=false
stage_video_media_metadata=false
[[ $1 != --stage-online ]] || stage_online=true
[[ $1 != --stage-rc49 ]] || stage_rc49=true
[[ $1 != --stage-video-media-metadata ]] || stage_video_media_metadata=true
METADATA="$(cd -- "$(dirname -- "$2")" && pwd)/$(basename -- "$2")"
readonly METADATA
shift 2
tenant_routing_enabled=''
membership_billing_recovery_mode=''
skydive_admission=''
while [[ $# -gt 0 ]]; do
  case "$1" in
    --tenant-routing-enabled)
      [[ $# -ge 2 && -z ${tenant_routing_enabled} && ( $2 == true || $2 == false ) ]] ||
        die "tenant routing requires one --tenant-routing-enabled true|false"
      [[ ${stage_online} != true || $2 == false ]] || die "online bridge stage cannot enable tenant routing"
      tenant_routing_enabled=$2
      ;;
    --skydive-admission)
      [[ $# -ge 2 && -z ${skydive_admission} && ${stage_online} == false && ${stage_rc49} == false &&
        ${stage_video_media_metadata} == false ]] || die "expected a single Skydive policy on an application stage"
      # Only non-secret, shell-safe coordinates may cross the SSH argument boundary.
      [[ $2 == off || $2 =~ ^recover:[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$ ||
        $2 =~ ^restricted:[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}:[1-9][0-9]{0,18}:[1-9][0-9]{0,9}$ ||
        $2 =~ ^limited:[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}:[1-9][0-9]{0,18}:[1-9][0-9]{0,9}:[1-9][0-9]{9}$ ]] ||
        die "invalid Skydive policy"
      skydive_admission=$2
      ;;
    --membership-billing-recovery-mode)
      [[ $# -ge 2 && -z ${membership_billing_recovery_mode} ]] ||
        die "membership billing recovery requires one --membership-billing-recovery-mode off|observe|apply|paused"
      case "$2" in
        off | observe | apply | paused) membership_billing_recovery_mode=$2 ;;
        *) die "membership billing recovery requires --membership-billing-recovery-mode off|observe|apply|paused" ;;
      esac
      ;;
    *) die "unknown stage option: $1" ;;
  esac
  shift 2
done
[[ -f "${METADATA}" ]] || die "metadata file is missing"
[[ -f "${CONTRACT}" && ! -L "${CONTRACT}" ]] || die "deployment contract is missing or unsafe"
for command_name in jq scp ssh; do
  command -v "${command_name}" >/dev/null 2>&1 || die "missing ${command_name}"
done
if [[ ${stage_online} == true ]]; then
  jq --exit-status '.release_purpose == "tenant-online-preparation" and .schema_contract == "bridge" and .frontend_mode == "external"' "${METADATA}" >/dev/null ||
    die "online stage requires the exact prepared external tenant bridge"
elif [[ ${stage_rc49} == true ]]; then
  jq --exit-status '.release_purpose == "rc49-online-preparation" and .schema_contract == "feature" and .frontend_mode == "external"' "${METADATA}" >/dev/null ||
    die "rc49 stage requires the exact prepared external rc49 feature"
elif [[ ${stage_video_media_metadata} == true ]]; then
  jq --exit-status '.release_purpose == "video-media-metadata-preparation" and .schema_contract == "feature" and .frontend_mode == "external"' "${METADATA}" >/dev/null ||
    die "video media metadata stage requires the exact prepared external feature"
else
  jq --exit-status '(.release_purpose // "application") == "application"' "${METADATA}" >/dev/null ||
    die "prepared artifacts require their explicit transition entry; ordinary stage is forbidden"
fi

KKAI_INFRA_SHA=''
KKAI_DEPLOYMENT_PROTOCOL=''
# shellcheck source=manual-deployment-contract.env
source "${CONTRACT}"
readonly KKAI_INFRA_SHA KKAI_DEPLOYMENT_PROTOCOL
[[ "${KKAI_INFRA_SHA}" =~ ^[0-9a-f]{40}$ ]] || die "invalid infrastructure SHA in deployment contract"
[[ "${KKAI_DEPLOYMENT_PROTOCOL}" == router-v3-staged ]] ||
  die "invalid deployment protocol in deployment contract"

version="$(jq --exit-status --raw-output '.version' "${METADATA}")"
source_sha="$(jq --exit-status --raw-output '.source_sha' "${METADATA}")"
image_tag="$(jq --exit-status --raw-output '.image_tag' "${METADATA}")"
schema_contract="$(jq --exit-status --raw-output '.schema_contract' "${METADATA}")"
frontend_mode="$(jq --exit-status --raw-output '.frontend_mode' "${METADATA}")"
if [[ -n ${skydive_admission} && ( ${frontend_mode} != external || ${schema_contract} != feature ) ]]; then
  die "Skydive policy requires an external feature release"
fi
archive_name="$(jq --exit-status --raw-output '.archive' "${METADATA}")"
archive_sha256="$(jq --exit-status --raw-output '.archive_sha256' "${METADATA}")"
platform="$(jq --exit-status --raw-output '.platform' "${METADATA}")"

[[ "${source_sha}" =~ ^[0-9a-f]{40}$ ]] || die "invalid source SHA"
[[ "${version}" =~ ^kkai-prod-[0-9]{8}\.[1-9][0-9]*-${source_sha:0:9}$ ]] ||
  die "invalid release version"
[[ "${image_tag}" == "kkai-newapi-manual:${version}" ]] || die "invalid image tag"
case "${schema_contract}" in
  feature | bridge) ;;
  *) die "invalid schema contract" ;;
esac
case "${frontend_mode}" in
  embedded | external) ;;
  *) die "invalid frontend mode" ;;
esac
if [[ ${tenant_routing_enabled} == true ]]; then
  [[ ${schema_contract} == feature && ${frontend_mode} == external ]] ||
    die "tenant routing requires an external feature release"
fi
[[ "${archive_name}" == "$(basename -- "${archive_name}")" ]] || die "invalid archive name"
[[ "${archive_sha256}" =~ ^[0-9a-f]{64}$ ]] || die "invalid archive checksum"
[[ "${platform}" == linux/amd64 ]] || die "invalid release platform"

archive="$(dirname -- "${METADATA}")/${archive_name}"
[[ -f "${archive}" ]] || die "release archive is missing"
ssh_multiplex="${KKAI_RELEASE_SSH_MULTIPLEX:-0}"
ssh_compression="${KKAI_RELEASE_SSH_COMPRESSION:-0}"
[[ ${ssh_multiplex} == 0 || ${ssh_multiplex} == 1 ]] || die 'KKAI_RELEASE_SSH_MULTIPLEX must be 0 or 1'
[[ ${ssh_compression} == 0 || ${ssh_compression} == 1 ]] || die 'KKAI_RELEASE_SSH_COMPRESSION must be 0 or 1'
# shellcheck source=release-record.sh
source "${ROOT}/scripts/kkai/release-record.sh"
stage_stdout=''
stage_stderr=''
evidence_dir=''
ssh_control_dir=''
cleanup_deploy() {
  local status=$?
  trap - EXIT
  kkai_record_finish "${status}"
  if [[ -n ${ssh_control_dir} ]]; then
    if [[ -S ${ssh_control_dir}/control ]]; then
      ssh "${SSH_OPTIONS[@]}" -O exit "${HOST}" >/dev/null 2>&1 || true
    fi
    rm -rf -- "${ssh_control_dir}" || true
  fi
  exit "${status}"
}
trap cleanup_deploy EXIT
kkai_record_init stage "${version}" "${source_sha}" "$(dirname -- "${METADATA}")"
# Keep reviewed controller output outside the immutable artifact. Each attempt
# owns a private directory, including failures and uncertain remote outcomes.
evidence_dir="$(mktemp -d "$(dirname -- "${METADATA}")/${version}.evidence.XXXXXX")" ||
  die "unable to create private controller evidence directory"
(
  umask 077
  for evidence_phase in preflight stage candidate-status; do
    : > "${evidence_dir}/${evidence_phase}.stdout"
    : > "${evidence_dir}/${evidence_phase}.stderr"
  done
) || die "unable to initialize controller evidence files"
stage_stdout="${evidence_dir}/stage.stdout"
stage_stderr="${evidence_dir}/stage.stderr"
printf 'RELEASE_EVIDENCE=%s\n' "${evidence_dir}" >&2
kkai_record_identity evidence_directory "$(basename -- "${evidence_dir}")"
kkai_record_identity archive_sha256 "${archive_sha256}"
kkai_record_identity archive_bytes "$(wc -c <"${archive}" | tr -d '[:space:]')"
kkai_record_identity infra_sha "${KKAI_INFRA_SHA}"
kkai_record_identity deployment_protocol "${KKAI_DEPLOYMENT_PROTOCOL}"
kkai_record_identity schema_contract "${schema_contract}"
kkai_record_identity frontend_mode "${frontend_mode}"
kkai_record_identity compression "${ssh_compression}"
kkai_record_identity ssh_multiplex "${ssh_multiplex}"
kkai_record_phase artifact-validation
[[ "$(sha256_file "${archive}")" == "${archive_sha256}" ]] || die "archive checksum mismatch"
if [[ ${stage_online} == true || ${stage_rc49} == true || ${stage_video_media_metadata} == true ]]; then
  command -v python3 >/dev/null 2>&1 || die "missing python3"
  preparation_protocol=tenant-online-v1
  [[ ${stage_rc49} != true ]] || preparation_protocol=rc49-expansion-v1
  [[ ${stage_video_media_metadata} != true ]] || preparation_protocol=video-media-metadata-v1
  python3 "${ROOT}/scripts/kkai/prepare-maintenance-release.py" verify \
    --metadata "${METADATA}" --planned-infra-sha "${KKAI_INFRA_SHA}" \
    --planned-deployment-protocol "${preparation_protocol}" ||
    die "online release plan no longer matches the exact installed controller and artifact"
fi
if jq --exit-status 'has("console_contract")' "${METADATA}" >/dev/null; then
  python3 "${ROOT}/scripts/kkai/verify-release-console-contract.py" "${METADATA}" ||
    die "release console contract does not match the image archive"
fi

readonly HOST=sys1
readonly KEY="${HOME}/.ssh/ovh_sys1"
readonly REMOTE_ARCHIVE="/tmp/newapi-manual-${version}.tar"
SSH_OPTIONS=(
  -i "${KEY}"
  -o IdentitiesOnly=yes
  -o BatchMode=yes
  -o ConnectTimeout=12
  -o ServerAliveInterval=15
  -o ServerAliveCountMax=3
  -o ProxyCommand=none
  -o ProxyJump=none
  -o KexAlgorithms=curve25519-sha256
)
if [[ ${ssh_multiplex} == 1 ]]; then
  # A short, private path avoids macOS Unix socket limits and unrelated sessions.
  ssh_control_dir="$(mktemp -d /tmp/kkai-release-ssh.XXXXXX)"
  SSH_OPTIONS+=(-o ControlMaster=auto -o ControlPersist=60 -o "ControlPath=${ssh_control_dir}/control")
fi
[[ ${ssh_compression} != 1 ]] || SSH_OPTIONS+=(-o Compression=yes)
readonly -a SSH_OPTIONS

query_candidate_status_once() {
  local status_rc=0

  if ssh "${SSH_OPTIONS[@]}" "${HOST}" \
      sudo -n /usr/local/sbin/kkai-newapi-manual-deploy candidate-status \
      > "${evidence_dir}/candidate-status.stdout" 2> "${evidence_dir}/candidate-status.stderr"; then
    status_rc=0
  else
    status_rc=$?
  fi
  cat -- "${evidence_dir}/candidate-status.stdout" "${evidence_dir}/candidate-status.stderr" >&2
  [[ ${status_rc} == 0 ]] && return 0
  printf 'candidate-status failed (exit %s); preserve the stage evidence and stop.\n' \
    "${status_rc}" >&2
  return "${status_rc}"
}

handle_uncertain_stage() {
  local reason=$1
  local stage_output=${2:-}

  [[ -z "${stage_output}" ]] || printf '%s\n' "${stage_output}" >&2
  printf '%s\n' "${reason}" >&2
  printf '%s\n' \
    'The remote stage may have completed; querying candidate-status exactly once.' >&2
  if query_candidate_status_once; then
    die 'candidate stage outcome is uncertain; use the candidate-status result above and do not retry stage'
  fi
  die 'candidate stage outcome is uncertain and candidate-status failed; preserve evidence and stop'
}

preflight_output=''
kkai_record_phase preflight
preflight_arguments=(
  --expected-infra-sha "${KKAI_INFRA_SHA}"
  --deployment-protocol "${KKAI_DEPLOYMENT_PROTOCOL}"
  --schema-contract "${schema_contract}"
  --frontend-mode "${frontend_mode}"
)
[[ "${frontend_mode}" == external ]] &&
  preflight_arguments+=(--defer-frontend-mode-gate)
[[ -z ${membership_billing_recovery_mode} ]] ||
  preflight_arguments+=(--membership-billing-recovery-mode "${membership_billing_recovery_mode}")
[[ -z ${skydive_admission} ]] || preflight_arguments+=(--skydive-admission "${skydive_admission}")
if ! ssh "${SSH_OPTIONS[@]}" "${HOST}" \
    sudo -n /usr/local/sbin/kkai-newapi-manual-deploy preflight \
      "${preflight_arguments[@]}" \
      > "${evidence_dir}/preflight.stdout" 2> "${evidence_dir}/preflight.stderr"; then
  cat -- "${evidence_dir}/preflight.stdout" "${evidence_dir}/preflight.stderr" >&2
  die "production preflight failed; archive was not uploaded"
fi
cat -- "${evidence_dir}/preflight.stderr" >&2
preflight_output="$(<"${evidence_dir}/preflight.stdout")"
# Bind a wrapped release to the controller and active topology seen before the build.
if [[ -n ${KKAI_EXPECTED_PREFLIGHT_SHA256:-} ]]; then
  [[ "$(sha256_file "${evidence_dir}/preflight.stdout")" == "${KKAI_EXPECTED_PREFLIGHT_SHA256}" ]] ||
    die "production preflight changed since build preparation; archive was not uploaded"
fi
require_single_exact_line \
  "${preflight_output}" \
  KKAI_PREFLIGHT_RESULT \
  KKAI_PREFLIGHT_RESULT=ready \
  "production preflight did not report ready"
require_single_exact_line \
  "${preflight_output}" \
  KKAI_INFRA_SHA \
  "KKAI_INFRA_SHA=${KKAI_INFRA_SHA}" \
  "production preflight infrastructure SHA mismatch"
require_single_exact_line \
  "${preflight_output}" \
  KKAI_DEPLOYMENT_PROTOCOL \
  "KKAI_DEPLOYMENT_PROTOCOL=${KKAI_DEPLOYMENT_PROTOCOL}" \
  "production preflight protocol mismatch"
require_single_exact_line \
  "${preflight_output}" \
  KKAI_SCHEMA_CONTRACT \
  "KKAI_SCHEMA_CONTRACT=${schema_contract}" \
  "production preflight schema contract mismatch"
require_single_exact_line \
  "${preflight_output}" \
  KKAI_FRONTEND_MODE \
  "KKAI_FRONTEND_MODE=${frontend_mode}" \
  "production preflight frontend mode mismatch"
if [[ -n ${membership_billing_recovery_mode} ]]; then
  require_single_exact_line \
    "${preflight_output}" \
    KKAI_MEMBERSHIP_BILLING_RECOVERY_MODE \
    "KKAI_MEMBERSHIP_BILLING_RECOVERY_MODE=${membership_billing_recovery_mode}" \
    "production preflight membership billing recovery mode mismatch"
fi
if [[ -n ${skydive_admission} ]]; then
  require_single_exact_line "${preflight_output}" KKAI_SKYDIVE_ADMISSION \
    "KKAI_SKYDIVE_ADMISSION=${skydive_admission}" "production preflight Skydive policy mismatch"
fi
printf '%s\n' "${preflight_output}"

kkai_record_phase upload
scp "${SSH_OPTIONS[@]}" -- "${archive}" "${HOST}:${REMOTE_ARCHIVE}"
stage_arguments=(
  --archive "${REMOTE_ARCHIVE}"
  --archive-sha256 "${archive_sha256}"
  --source-sha "${source_sha}"
  --version "${version}"
  --image-tag "${image_tag}"
  --expected-infra-sha "${KKAI_INFRA_SHA}"
  --deployment-protocol "${KKAI_DEPLOYMENT_PROTOCOL}"
  --schema-contract "${schema_contract}"
  --frontend-mode "${frontend_mode}"
)
[[ -z ${tenant_routing_enabled} ]] || stage_arguments+=(--tenant-routing-enabled "${tenant_routing_enabled}")
[[ -z ${membership_billing_recovery_mode} ]] ||
  stage_arguments+=(--membership-billing-recovery-mode "${membership_billing_recovery_mode}")
[[ -z ${skydive_admission} ]] || stage_arguments+=(--skydive-admission "${skydive_admission}")
stage_statuses=()
kkai_record_phase load-stage
if ssh "${SSH_OPTIONS[@]}" "${HOST}" \
    sudo -n /usr/local/sbin/kkai-newapi-manual-deploy stage \
      "${stage_arguments[@]}" 2>"${stage_stderr}" |
    tee "${stage_stdout}"; then
  stage_statuses=("${PIPESTATUS[@]}")
else
  stage_statuses=("${PIPESTATUS[@]}")
fi
if [[ "${stage_statuses[0]:-1}" -ne 0 || "${stage_statuses[1]:-1}" -ne 0 ]]; then
  [[ ! -s "${stage_stderr}" ]] || cat -- "${stage_stderr}" >&2
  handle_uncertain_stage 'candidate stage command failed'
fi
[[ ! -s "${stage_stderr}" ]] || cat -- "${stage_stderr}" >&2
stage_output="$(<"${stage_stdout}")"
if ! validate_stage_output "${stage_output}" "${version}" "${frontend_mode}" "${membership_billing_recovery_mode}"; then
  handle_uncertain_stage "${stage_validation_error}" "${stage_output}"
fi
kkai_record_identity target_slot "$(sed -n 's/^KKAI_CANDIDATE_SLOT=//p' <<<"${stage_output}")"
kkai_record_phase_end
