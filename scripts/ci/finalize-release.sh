#!/usr/bin/env bash
# Finalizes a stable or nightly mterm GitHub Release.
#
# Stable releases expect the draft release (with GitHub-generated notes and
# assets) to exist already. Nightly releases delete every previous nightly
# release record and create a fresh prerelease on every run.
set -euo pipefail

channel="${1:?release channel is required: stable or nightly}"
tag="${2:-}"
assets_dir="${3:-}"
version="${VERSION:-${tag#v}}"
commit="${GITHUB_SHA:-$(git rev-parse HEAD)}"
repository="${GH_REPO:-${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}}"
export GH_REPO="${repository}"

if [[ "${channel}" != "stable" && "${channel}" != "nightly" ]]; then
	echo "unsupported release channel: ${channel}" >&2
	exit 2
fi
if [[ -z "${tag}" ]]; then
	if [[ "${channel}" == "nightly" ]]; then
		tag="nightly"
	else
		tag="${GITHUB_REF_NAME:?GITHUB_REF_NAME is required for a stable release}"
	fi
fi
if [[ "${channel}" == "nightly" && "${tag}" != "nightly" ]]; then
	echo "nightly channel must use the nightly tag" >&2
	exit 2
fi
if [[ -z "${version}" ]]; then
	version="${tag#v}"
fi
if [[ -z "${assets_dir}" || ! -d "${assets_dir}" ]]; then
	echo "missing release assets directory: ${assets_dir:-<empty>}" >&2
	exit 1
fi
for required in gh jq; do
	if ! command -v "${required}" >/dev/null 2>&1; then
		echo "${required} is required to finalize a release" >&2
		exit 1
	fi
done

assets_dir="$(cd "${assets_dir}" && pwd)"
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
work="${root}/dist/release-finalize/${channel}-${tag//\//-}"
case "${work}" in
	"${root}"/dist/release-finalize/*) ;;
	*)
		echo "refusing to clean unexpected release work directory: ${work}" >&2
		exit 1
		;;
esac
rm -rf -- "${work}"
mkdir -p "${work}"

manifest_file="${assets_dir}/mterm-manifest.json"
checksum_file="${assets_dir}/mterm-${version}-SHA256SUMS"
if [[ ! -f "${manifest_file}" || ! -f "${checksum_file}" ]]; then
	echo "release manifest/checksums are missing; run cmd/release-notes manifest before finalizing" >&2
	exit 1
fi

published_at="${PUBLISHED_AT:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
release_notes="${work}/release-notes.md"

list_releases_json() {
	gh api --paginate "repos/${repository}/releases?per_page=100" | jq -s 'add // []'
}

render_notes() {
	local changelog_file="${1:-}"
	local args=(
		--assets "${assets_dir}"
		--repository "${repository}"
		--version "${version}"
		--tag "${tag}"
		--commit "${commit}"
		--channel "${channel}"
		--published-at "${published_at}"
		--out "${release_notes}"
	)
	if [[ -n "${changelog_file}" ]]; then
		args+=(--changelog-file "${changelog_file}")
	fi
	(
		cd "${root}"
		go run ./cmd/release-notes render "${args[@]}"
	)
}

if [[ "${channel}" == "stable" ]]; then
	releases_json="$(list_releases_json)"
	release_id="$(jq -r --arg tag "${tag}" \
		'[.[] | select(.tag_name == $tag)] | sort_by(.created_at // "") | last | .id // empty' <<<"${releases_json}")"
	if [[ -z "${release_id}" ]]; then
		echo "draft release ${tag} could not be resolved" >&2
		exit 1
	fi
	changelog_file="${work}/changelog.md"
	jq -r --arg tag "${tag}" \
		'[.[] | select(.tag_name == $tag)] | sort_by(.created_at // "") | last | .body // ""' \
		<<<"${releases_json}" >"${changelog_file}"
	render_notes "${changelog_file}"
	jq -n \
		--arg tag "${tag}" \
		--arg commit "${commit}" \
		--arg name "mterm ${tag}" \
		--rawfile body "${release_notes}" \
		'{tag_name: $tag, target_commitish: $commit, name: $name, body: $body, draft: false, prerelease: false, make_latest: "true"}' |
		gh api --method PATCH "repos/${repository}/releases/${release_id}" --input - >/dev/null
	final_release="$(gh api "repos/${repository}/releases/${release_id}")"
	if [[ "$(jq -r '.tag_name' <<<"${final_release}")" != "${tag}" ||
		"$(jq -r '.draft' <<<"${final_release}")" != "false" ]]; then
		echo "stable release ${tag} was not published correctly" >&2
		exit 1
	fi
	echo "Published stable release ${tag} (${release_id})"
	exit 0
fi

render_notes ""
releases_json="$(list_releases_json)"
while IFS= read -r release_id; do
	[[ -n "${release_id}" ]] || continue
	echo "Deleting previous nightly release ${release_id}"
	gh api --method DELETE "repos/${repository}/releases/${release_id}" >/dev/null
done < <(jq -r --arg tag "${tag}" \
	'.[] | select((.tag_name // "") == $tag or ((.name // "") | startswith("mterm Nightly"))) | .id' \
	<<<"${releases_json}")

release_json="$(
	jq -n \
		--arg tag "${tag}" \
		--arg commit "${commit}" \
		--arg name "mterm Nightly" \
		--rawfile body "${release_notes}" \
		'{tag_name: $tag, target_commitish: $commit, name: $name, body: $body, draft: false, prerelease: true, make_latest: "false"}' |
		gh api --method POST "repos/${repository}/releases" --input -
)"
release_id="$(jq -r '.id // empty' <<<"${release_json}")"
if [[ -z "${release_id}" ]]; then
	echo "failed to create a fresh nightly release" >&2
	exit 1
fi
echo "Created fresh nightly release ${tag} (${release_id})"

gh release upload "${tag}" "${assets_dir}"/* --clobber
asset_count="$(find "${assets_dir}" -mindepth 1 -maxdepth 1 -type f | wc -l | tr -d ' ')"
uploaded="$(gh release view "${tag}" --json assets --jq '.assets | length')"
if [[ "${uploaded}" -ne "${asset_count}" ]]; then
	echo "nightly release has ${uploaded} assets, expected ${asset_count}" >&2
	exit 1
fi
final_release="$(gh api "repos/${repository}/releases/${release_id}")"
if [[ "$(jq -r '.tag_name' <<<"${final_release}")" != "${tag}" ||
	"$(jq -r '.draft' <<<"${final_release}")" != "false" ||
	"$(jq -r '.prerelease' <<<"${final_release}")" != "true" ]]; then
	echo "nightly release ${tag} was not finalized correctly" >&2
	exit 1
fi
nightly_count="$(list_releases_json | jq --arg tag "${tag}" '[.[] | select(.tag_name == $tag)] | length')"
if [[ "${nightly_count}" -ne 1 ]]; then
	echo "expected exactly one nightly release, found ${nightly_count}" >&2
	exit 1
fi
echo "Published fresh nightly release ${tag} (${release_id}) with ${uploaded} assets"
