#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
set -Eeuo pipefail

ROOT="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
readonly ROOT
export GIT_NO_LAZY_FETCH=1

die() {
  echo "build-manual-release: $*" >&2
  exit 1
}

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
    return
  fi
  shasum -a 256 "$1" | awk '{print $1}'
}

output_dir="${ROOT}/.local-releases"
version=''
schema_contract=''
frontend_mode=''
prepare_maintenance=false
prepare_online=false
online_release_purpose=''
planned_infra_sha=''
planned_deployment_protocol=''
builder="${BUILDX_BUILDER:-kkai-mirror-builder}"
go_build_parallelism="${KKAI_GO_BUILD_PARALLELISM:-4}"
media_build_parallelism="${KKAI_MEDIA_BUILD_PARALLELISM:-2}"
resource_profile=conservative
build_cpu_quota="${KKAI_BUILDX_CPU_QUOTA:-200000}"
build_memory_limit="${KKAI_BUILDX_MEMORY:-3g}"
cpu_quota_explicit=false
memory_limit_explicit=false
build_http_proxy="${BUILD_HTTP_PROXY:-${HTTP_PROXY:-}}"
build_https_proxy="${BUILD_HTTPS_PROXY:-${HTTPS_PROXY:-}}"
build_no_proxy="${BUILD_NO_PROXY:-${NO_PROXY:-}}"
build_lock_dir="${TMPDIR:-/tmp}/kkai-newapi-manual-build.lock"
build_source_dir=''
ffmpeg_download=''

release_build_lock() {
  if [[ -n "${ffmpeg_download}" ]]; then
    rm -f -- "${ffmpeg_download}"
  fi
  if [[ -n "${build_source_dir}" ]]; then
    rm -rf -- "${build_source_dir}"
  fi
  rm -f -- "${build_lock_dir}/pid" 2>/dev/null || true
  rmdir -- "${build_lock_dir}" 2>/dev/null || true
}

finish_build() {
  local status=$?
  if declare -F kkai_record_finish >/dev/null; then
    kkai_record_finish "${status}" || true
  fi
  release_build_lock || true
  exit "${status}"
}

acquire_build_lock() {
  local lock_pid=''

  if mkdir -m 700 -- "${build_lock_dir}" 2>/dev/null; then
    trap finish_build EXIT
    if ! printf '%s\n' "$$" > "${build_lock_dir}/pid"; then
      release_build_lock
      die "unable to record local build lock owner"
    fi
    return
  fi

  if [[ -r "${build_lock_dir}/pid" ]]; then
    lock_pid="$(<"${build_lock_dir}/pid")"
  fi
  if [[ "${lock_pid}" =~ ^[0-9]+$ ]] && kill -0 "${lock_pid}" 2>/dev/null; then
    die "another local New API build is running (pid ${lock_pid})"
  fi
  die "build lock exists at ${build_lock_dir}; verify and remove it before retrying"
}

set_build_resource() {
  local resource=$1
  local resource_value
  [[ "${resource}" == *=* ]] || die "build resource must use key=value"
  resource_value=${resource#*=}
  [[ -n "${resource_value}" ]] || die "build resource value must not be empty"
  case "${resource%%=*}" in
    cpu-quota) build_cpu_quota=${resource_value}; cpu_quota_explicit=true ;;
    memory) build_memory_limit=${resource_value}; memory_limit_explicit=true ;;
    *) die "unsupported build resource: ${resource%%=*}" ;;
  esac
}

resolve_builder_endpoint_host() {
  local endpoint=$1

  # Buildx can report either a Docker context name or a direct local socket URI.
  # Resolve context names through Docker, while keeping direct URIs untouched.
  case "${endpoint}" in
    unix:///* | npipe:///*)
      printf '%s\n' "${endpoint}"
      ;;
    *)
      docker context inspect "${endpoint}" --format '{{.Endpoints.docker.Host}}'
      ;;
  esac
}

while (( $# > 0 )); do
  case "$1" in
    --require-skydive-media)
      [[ -n "${KKAI_SKYDIVE_BUILD_INPUTS:-}" ]] ||
        die "inherited Skydive policy requires KKAI_SKYDIVE_BUILD_INPUTS"
      shift
      continue
      ;;
    --prepare-maintenance)
      prepare_maintenance=true
      shift
      continue
      ;;
    --prepare-online)
      prepare_online=true
      shift
      continue
      ;;
    --no-resource-limits)
      build_cpu_quota=''
      build_memory_limit=''
      cpu_quota_explicit=true
      memory_limit_explicit=true
      shift
      continue
      ;;
  esac
  [[ $# -ge 2 ]] || die "missing value for $1"
  case "$1" in
    --output-dir) output_dir=$2 ;;
    --schema-contract) schema_contract=$2 ;;
    --frontend-mode) frontend_mode=$2 ;;
    --planned-infra-sha) planned_infra_sha=$2 ;;
    --planned-deployment-protocol) planned_deployment_protocol=$2 ;;
    --version) version=$2 ;;
    --builder) builder=$2 ;;
    --resource-profile) resource_profile=$2 ;;
    --go-build-parallelism) go_build_parallelism=$2 ;;
    --media-build-parallelism) media_build_parallelism=$2 ;;
    --resource) set_build_resource "$2" ;;
    --cpu-quota)
      [[ -n "$2" ]] || die "cpu quota must not be empty"
      build_cpu_quota=$2
      cpu_quota_explicit=true
      ;;
    --memory)
      [[ -n "$2" ]] || die "memory limit must not be empty"
      build_memory_limit=$2
      memory_limit_explicit=true
      ;;
    *) die "unsupported argument: $1" ;;
  esac
  shift 2
done
case "${resource_profile}" in
  conservative) profile_cpu_quota=200000; profile_memory_limit=3g ;;
  balanced) profile_cpu_quota=400000; profile_memory_limit=4g ;;
  *) die "resource profile must be conservative or balanced" ;;
esac
if [[ "${cpu_quota_explicit}" == false && -z "${KKAI_BUILDX_CPU_QUOTA:-}" ]]; then
  build_cpu_quota=${profile_cpu_quota}
fi
if [[ "${memory_limit_explicit}" == false && -z "${KKAI_BUILDX_MEMORY:-}" ]]; then
  build_memory_limit=${profile_memory_limit}
fi
[[ -n "${schema_contract}" ]] ||
  die "schema contract must be selected explicitly with --schema-contract bridge|feature"
case "${schema_contract}" in
  feature | bridge) ;;
  *) die "schema contract must be feature or bridge" ;;
esac
[[ -n "${frontend_mode}" ]] ||
  die "frontend mode must be selected explicitly with --frontend-mode embedded|external"
case "${frontend_mode}" in
  embedded | external) ;;
  *) die "frontend mode must be embedded or external" ;;
esac
if [[ "${prepare_online}" == true ]]; then
  [[ "${prepare_maintenance}" == false && "${frontend_mode}" == external ]] ||
    die "online preparation requires external frontend and no maintenance mode"
  [[ "${planned_infra_sha}" =~ ^[0-9a-f]{40}$ ]] || die "online preparation requires exact planned infrastructure SHA"
  case "${planned_deployment_protocol}:${schema_contract}" in
    tenant-online-v1:bridge) online_release_purpose=tenant-online-preparation ;;
    rc49-expansion-v1:feature) online_release_purpose=rc49-online-preparation ;;
    video-media-metadata-v1:feature) online_release_purpose=video-media-metadata-preparation ;;
    *) die "online preparation requires tenant-online-v1 bridge, rc49-expansion-v1 feature or video-media-metadata-v1 feature" ;;
  esac
  command -v python3 >/dev/null || die "missing python3"
elif [[ "${prepare_maintenance}" == true ]]; then
  [[ "${schema_contract}" == feature && "${frontend_mode}" == external ]] ||
    die "maintenance preparation requires feature schema and external frontend"
  [[ "${planned_infra_sha}" =~ ^[0-9a-f]{40}$ ]] || die "maintenance preparation requires planned infrastructure SHA"
  case "${planned_deployment_protocol}" in
    rc41-maintenance-v1 | tenant-maintenance-v1 | tenant-maintenance-v2) ;;
    *) die "maintenance preparation requires planned deployment protocol rc41-maintenance-v1, tenant-maintenance-v1 or tenant-maintenance-v2" ;;
  esac
  command -v python3 >/dev/null || die "missing python3"
elif [[ -n "${planned_infra_sha}" || -n "${planned_deployment_protocol}" ]]; then
  die "planned infrastructure arguments require --prepare-maintenance or --prepare-online"
fi
[[ "${builder}" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] ||
  die "invalid Buildx builder name"
[[ "${go_build_parallelism}" =~ ^([1-9]|[1-5][0-9]|6[0-4])$ ]] ||
  die "Go build parallelism must be an integer from 1 to 64"
[[ "${media_build_parallelism}" =~ ^([1-9]|[1-5][0-9]|6[0-4])$ ]] ||
  die "media build parallelism must be an integer from 1 to 64"
if [[ -n "${build_cpu_quota}" ]]; then
  [[ "${build_cpu_quota}" =~ ^[1-9][0-9]{0,6}$ ]] ||
    die "cpu quota must be a positive integer (microseconds per 100ms)"
fi
if [[ -n "${build_memory_limit}" ]]; then
  [[ "${build_memory_limit}" =~ ^[1-9][0-9]*([bBkKmMgGtTpP][iI]?[bB]?)?$ ]] ||
    die "memory limit must be a positive Docker size such as 4g"
fi

for command_name in docker git jq tar mktemp; do
  command -v "${command_name}" >/dev/null 2>&1 || die "missing ${command_name}"
done
[[ "$(git -C "${ROOT}" branch --show-current)" == production/kkrich ]] ||
  die "production builds require branch production/kkrich"
[[ -z "$(git -C "${ROOT}" status --porcelain=v1 --untracked-files=all)" ]] ||
  die "production builds require a clean worktree"

source_sha="$(git -C "${ROOT}" rev-parse HEAD)"
[[ "${source_sha}" =~ ^[0-9a-f]{40}$ ]] || die "invalid source SHA"
git -C "${ROOT}" cat-file -e "${source_sha}^{commit}" ||
  die "source commit object is unavailable"
if [[ "${prepare_maintenance}" == true || "${prepare_online}" == true ]]; then
  source_git_dir="$(git -C "${ROOT}" rev-parse --absolute-git-dir)"
fi
if [[ -z "${version}" ]]; then
  version="kkai-prod-$(date -u +%Y%m%d).$(date -u +%s)-${source_sha:0:9}"
fi
[[ "${version}" =~ ^kkai-prod-[0-9]{8}\.[1-9][0-9]*-${source_sha:0:9}$ ]] ||
  die "invalid version for source ${source_sha}"

image_tag="kkai-newapi-manual:${version}"
case "${frontend_mode}" in
  embedded) docker_target=runtime-embedded ;;
  external) docker_target=runtime-external ;;
esac
mkdir -p -- "${output_dir}"
output_dir="$(cd -- "${output_dir}" && pwd)"
archive="${output_dir}/${version}.tar"
metadata="${output_dir}/${version}.json"

acquire_build_lock
[[ ! -e "${archive}" && ! -e "${metadata}" && ! -e "${output_dir}/${version}.maintenance.json" ]] ||
  die "release output already exists"

# shellcheck source=release-record.sh
source "${ROOT}/scripts/kkai/release-record.sh"
kkai_record_init backend-build "${version}" "${source_sha}" "${output_dir}"
kkai_record_identity profile "${resource_profile}"
kkai_record_identity builder "${builder}"
kkai_record_identity cpu_quota "${build_cpu_quota:-builder-default}"
kkai_record_identity memory_limit "${build_memory_limit:-builder-default}"
kkai_record_identity go_parallelism "${go_build_parallelism}"
kkai_record_identity media_parallelism "${media_build_parallelism}"
kkai_record_identity frontend_mode "${frontend_mode}"
kkai_record_identity schema_contract "${schema_contract}"
kkai_record_phase source-export

# Code and pinned build inputs come from the recorded commit, so other terminals
# can keep editing the checkout without changing the release or its provenance.
build_source_dir="$(mktemp -d "${TMPDIR:-/tmp}/kkai-newapi-build-source.XXXXXX")"
git -C "${ROOT}" archive --format=tar "${source_sha}" | tar -xf - -C "${build_source_dir}" ||
  die "source tree cannot be archived"

media_dockerfile="${build_source_dir}/build/kkai-image/Dockerfile"
ffmpeg_version="$(sed -n 's/^ARG FFMPEG_VERSION=//p' "${media_dockerfile}")"
ffmpeg_sha256="$(sed -n 's/^ARG FFMPEG_SOURCE_SHA256=//p' "${media_dockerfile}")"
[[ "${ffmpeg_version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ && "${ffmpeg_sha256}" =~ ^[0-9a-f]{64}$ ]] ||
  die "invalid pinned FFmpeg source identity"
ffmpeg_archive="${KKAI_FFMPEG_SOURCE_ARCHIVE:-}"
if [[ -z "${ffmpeg_archive}" ]]; then
  ffmpeg_cache_dir="${XDG_CACHE_HOME:-${HOME}/.cache}/kkai-newapi/ffmpeg"
  mkdir -p -- "${ffmpeg_cache_dir}"
  ffmpeg_archive="${ffmpeg_cache_dir}/ffmpeg-${ffmpeg_version}-${ffmpeg_sha256}.tar.bz2"
  if [[ ! -f "${ffmpeg_archive}" || "$(sha256_file "${ffmpeg_archive}")" != "${ffmpeg_sha256}" ]]; then
    command -v curl >/dev/null 2>&1 || die "missing curl for official FFmpeg source download"
    ffmpeg_download="$(mktemp "${ffmpeg_cache_dir}/.ffmpeg-${ffmpeg_version}.XXXXXX")"
    curl --fail --location --retry 5 --retry-all-errors --retry-delay 2 \
      --connect-timeout 20 --max-time 1800 \
      --output "${ffmpeg_download}" "https://ffmpeg.org/releases/ffmpeg-${ffmpeg_version}.tar.bz2" ||
      die "official FFmpeg source download failed"
    [[ "$(sha256_file "${ffmpeg_download}")" == "${ffmpeg_sha256}" ]] ||
      die "FFmpeg source archive does not match the pinned SHA-256"
    mv -- "${ffmpeg_download}" "${ffmpeg_archive}"
    ffmpeg_download=''
  fi
fi
[[ -f "${ffmpeg_archive}" && "$(sha256_file "${ffmpeg_archive}")" == "${ffmpeg_sha256}" ]] ||
  die "FFmpeg source archive does not match the pinned SHA-256"
cp -- "${ffmpeg_archive}" "${build_source_dir}/build/kkai-image/ffmpeg/ffmpeg-${ffmpeg_version}.tar.bz2"

kkai_record_phase builder-preflight
if ! builder_info="$(docker buildx inspect "${builder}" 2>&1)"; then
  die "Buildx builder ${builder} is unavailable"
fi
grep -Eq '^Driver:[[:space:]]+docker-container$' <<<"${builder_info}" ||
  die "Buildx builder ${builder} must use the docker-container driver"
[[ "$(grep -Ec '^Endpoint:[[:space:]]+' <<<"${builder_info}")" -eq 1 ]] ||
  die "Buildx builder ${builder} must have exactly one node endpoint"
builder_endpoint="$(sed -n 's/^Endpoint:[[:space:]]*//p' <<<"${builder_info}")"
builder_endpoint_host="$(resolve_builder_endpoint_host "${builder_endpoint}" 2>/dev/null || true)"
case "${builder_endpoint_host}" in
  unix:///* | npipe:///*) ;;
  *) die "Buildx builder ${builder} must use a local Docker context (got ${builder_endpoint})" ;;
esac
if ! builder_info="$(docker buildx inspect --bootstrap "${builder}" 2>&1)"; then
  die "Buildx builder ${builder} failed to bootstrap"
fi
grep -Eq 'linux/amd64([[:space:],/]|$)' <<<"${builder_info}" ||
  die "Buildx builder ${builder} does not advertise linux/amd64"
if [[ -n "${build_cpu_quota}" || -n "${build_memory_limit}" ]] &&
  ! docker buildx build --help 2>&1 | grep -Fq -- '--resource'; then
  die "this Docker Buildx does not support --resource; upgrade Docker Desktop or use --no-resource-limits"
fi
echo "Using Buildx builder: ${builder}"
echo "Go build parallelism: ${go_build_parallelism}"
echo "Media build parallelism: ${media_build_parallelism}"
echo "Frontend mode: ${frontend_mode}"
echo "Resource profile: ${resource_profile}"
if [[ -n "${build_cpu_quota}" || -n "${build_memory_limit}" ]]; then
  echo "Build resource limits: cpu-quota=${build_cpu_quota:-default}, memory=${build_memory_limit:-default}"
else
  echo "Build resource limits: builder defaults"
fi

build_args=(buildx build --builder "${builder}")
if [[ -n ${KKAI_SKYDIVE_BUILD_INPUTS:-} ]]; then
  skydive_oci="$(bash "${build_source_dir}/build/kkai-image/skydive/prepare.sh" "${builder_endpoint_host}")" ||
    die "Skydive media input verification failed"
  build_args+=(--build-arg SKYDIVE_MEDIA=on --build-arg SKYDIVE_PYTHON_IMAGE=python_local
    --build-context "python_local=${skydive_oci}")
fi
if [[ -n "${build_cpu_quota}" ]]; then
  build_args+=(--resource "cpu-quota=${build_cpu_quota}")
fi
if [[ -n "${build_memory_limit}" ]]; then
  build_args+=(--resource "memory=${build_memory_limit}")
fi
if [[ -n "${build_http_proxy}" ]]; then
  build_args+=(--build-arg "HTTP_PROXY=${build_http_proxy}")
  build_args+=(--build-arg "http_proxy=${build_http_proxy}")
fi
if [[ -n "${build_https_proxy}" ]]; then
  build_args+=(--build-arg "HTTPS_PROXY=${build_https_proxy}")
  build_args+=(--build-arg "https_proxy=${build_https_proxy}")
fi
if [[ -n "${build_no_proxy}" ]]; then
  build_args+=(--build-arg "NO_PROXY=${build_no_proxy}")
  build_args+=(--build-arg "no_proxy=${build_no_proxy}")
fi

console_contract="$(jq -ce --arg profile "${schema_contract}" '.[$profile]' "${build_source_dir}/common/console_contract.json")"

kkai_record_phase buildkit
docker "${build_args[@]}" \
  --platform linux/amd64 \
  --target "${docker_target}" \
  --file "${build_source_dir}/build/kkai-image/Dockerfile" \
  --build-context "kkai_image=${build_source_dir}/build/kkai-image" \
  --build-arg "APP_VERSION=${version}" \
  --build-arg "KKAI_SCHEMA_CONTRACT=${schema_contract}" \
  --build-arg "KKAI_CONSOLE_CONTRACT=${console_contract}" \
  --build-arg "KKAI_FRONTEND_MODE=${frontend_mode}" \
  --build-arg "SOURCE_REVISION=${source_sha}" \
  --build-arg "GO_BUILD_PARALLELISM=${go_build_parallelism}" \
  --build-arg "MEDIA_BUILD_PARALLELISM=${media_build_parallelism}" \
  --tag "${image_tag}" \
  --output "type=docker,dest=${archive}" \
  "${build_source_dir}"

kkai_record_phase archive-metadata
archive_sha256="$(sha256_file "${archive}")"
kkai_record_identity archive_sha256 "${archive_sha256}"
kkai_record_identity archive_bytes "$(wc -c < "${archive}" | tr -d '[:space:]')"
jq --null-input \
  --arg version "${version}" \
  --arg source_sha "${source_sha}" \
  --arg image_tag "${image_tag}" \
  --argjson console_contract "${console_contract}" \
  --arg schema_contract "${schema_contract}" \
  --arg frontend_mode "${frontend_mode}" \
  --arg archive "$(basename -- "${archive}")" \
  --arg archive_sha256 "${archive_sha256}" \
  --argjson prepare_maintenance "${prepare_maintenance}" \
  --argjson prepare_online "${prepare_online}" \
  --arg online_release_purpose "${online_release_purpose}" \
  '{
    version: $version,
    source_sha: $source_sha,
    image_tag: $image_tag,
    schema_contract: $schema_contract,
    console_contract: $console_contract,
    frontend_mode: $frontend_mode,
    archive: $archive,
    archive_sha256: $archive_sha256,
    platform: "linux/amd64"
  } + (if $prepare_online then {release_purpose: $online_release_purpose}
       elif $prepare_maintenance then {release_purpose: "maintenance-preparation"} else {} end)' > "${metadata}"

if [[ "${prepare_maintenance}" == true || "${prepare_online}" == true ]]; then
  kkai_record_phase maintenance
  GIT_DIR="${source_git_dir}" GIT_WORK_TREE="${build_source_dir}" \
    python3 "${build_source_dir}/scripts/kkai/prepare-maintenance-release.py" create \
    --metadata "${metadata}" \
    --planned-infra-sha "${planned_infra_sha}" \
    --planned-deployment-protocol "${planned_deployment_protocol}"
fi

kkai_record_phase_end
echo "MANUAL_RELEASE_METADATA=${metadata}"
