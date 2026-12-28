#!/usr/bin/env bash
# Run only in a private, disposable build context. Print the pinned OCI URI.
set -Eeuo pipefail
umask 077

here="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
endpoint=${1:?expected a local Docker endpoint}
materials=${KKAI_SKYDIVE_BUILD_INPUTS:?missing Skydive build inputs}
[[ ! -e ${here}/../../../.git ]] ||
  { echo 'do not stage private Skydive inputs in a checkout' >&2; exit 1; }
[[ ${endpoint} == unix:///* && ${materials} == /* && -d ${materials} ]] ||
  { echo 'Skydive requires a local Docker socket and an absolute input directory' >&2; exit 1; }

# Never copy an entire SDK installation or send the private input directory
# to a builder. SHA256SUMS is part of the selected source snapshot.
mkdir "${here}/inputs"
mkdir "${here}/inputs/skydive" "${here}/inputs/wheels"
while read -r hash file; do
  [[ ${hash} =~ ^[0-9a-f]{64}$ && ${file} =~ ^(skydive/[a-z_]+\.py|wheels/[a-zA-Z0-9_.-]+\.whl)$ ]] ||
    { echo 'invalid Skydive input manifest' >&2; exit 1; }
  input="${materials}/${file}"
  [[ -f ${input} && ! -L ${input} && ! -L ${materials}/${file%/*} ]] ||
    { echo "missing or linked Skydive input: ${file}" >&2; exit 1; }
  cat -- "${input}" >"${here}/inputs/${file}"
done <"${here}/SHA256SUMS"
(cd "${here}/inputs" && shasum -a 256 -c ../SHA256SUMS >/dev/null) ||
  { echo 'Skydive input digest mismatch' >&2; exit 1; }

# Use the locally cached amd64 manifest even when the registry mirror cannot
# resolve its digest. BuildKit also verifies the referenced content by digest.
python_image="$(sed -n 's/^ARG SKYDIVE_PYTHON_IMAGE=//p' "${here}/../Dockerfile")"
[[ ${python_image} =~ ^python:3\.12-slim-bookworm@sha256:[0-9a-f]{64}$ ]] ||
  { echo 'missing pinned Skydive Python image' >&2; exit 1; }
oci="${here}/../../skydive-python-oci"
mkdir "${oci}"
docker --host "${endpoint}" image save --platform linux/amd64 "${python_image}" | tar -xf - -C "${oci}"
[[ -f ${oci}/blobs/sha256/${python_image##*:} ]] ||
  { echo 'cached Python image does not contain the pinned amd64 manifest' >&2; exit 1; }
printf 'oci-layout://%s@%s\n' "${oci}" "${python_image##*@}"
