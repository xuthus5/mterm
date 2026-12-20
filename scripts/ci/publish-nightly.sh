#!/usr/bin/env bash
# Creates or updates the rolling "nightly" prerelease with the current assets.
set -euo pipefail

tag="${1:-nightly}"
assets_dir="${2:?assets directory is required}"
version="${VERSION:-${tag}}"
commit="${GITHUB_SHA:-$(git rev-parse HEAD)}"
repository="${GH_REPO:-${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is required}}"
export GH_REPO="${repository}"

if [[ "${tag}" != "nightly" ]]; then
	echo "nightly release must use the nightly tag" >&2
	exit 2
fi
for required in gh jq; do
	if ! command -v "${required}" >/dev/null 2>&1; then
		echo "${required} is required to publish a nightly release" >&2
		exit 1
	fi
done
if [[ ! -d "${assets_dir}" ]]; then
	echo "missing nightly assets directory: ${assets_dir}" >&2
	exit 1
fi

asset_count="$(find "${assets_dir}" -mindepth 1 -maxdepth 1 -type f | wc -l | tr -d ' ')"
if [[ "${asset_count}" -eq 0 ]]; then
	echo "no nightly release assets found under ${assets_dir}" >&2
	exit 1
fi

workflow_url="${GITHUB_SERVER_URL:-https://github.com}/${GITHUB_REPOSITORY}/actions/runs/${GITHUB_RUN_ID:-unknown}"
body="$(
	printf 'Automated nightly build from commit `%s`.\n\n- Version: `%s`\n- Commit: `%s`\n- Workflow: %s\n' \
		"${commit}" "${version}" "${commit}" "${workflow_url}"
)"

releases_json="$(gh api --paginate "repos/${repository}/releases?per_page=100" | jq -s 'add // []')"
release_id="$(jq -r --arg tag "${tag}" \
	'[.[] | select(.tag_name == $tag)] | sort_by(.created_at // "") | last | .id // empty' <<<"${releases_json}")"
if [[ -z "${release_id}" ]]; then
	echo "Creating nightly release for ${tag}"
	jq -n \
		--arg tag "${tag}" \
		--arg commit "${commit}" \
		--arg body "${body}" \
		'{
			tag_name: $tag,
			target_commitish: $commit,
			name: "mterm Nightly",
			body: $body,
			draft: false,
			prerelease: true,
			make_latest: "false",
			generate_release_notes: false
		}' |
		gh api --method POST "repos/${repository}/releases" --input - >/dev/null
else
	echo "Updating nightly release ${tag} (${release_id})"
	gh api --paginate "repos/${repository}/releases/${release_id}/assets?per_page=100" |
		jq -s 'add // []' |
		jq -r '.[].id' |
		while IFS= read -r asset_id; do
			[[ -n "${asset_id}" ]] || continue
			gh api --method DELETE "repos/${repository}/releases/assets/${asset_id}" >/dev/null
		done
	jq -n --arg body "${body}" \
		'{
			name: "mterm Nightly",
			body: $body,
			draft: false,
			prerelease: true,
			make_latest: "false"
		}' |
		gh api --method PATCH "repos/${repository}/releases/${release_id}" --input - >/dev/null
fi

gh release upload "${tag}" "${assets_dir}"/* --clobber
uploaded="$(gh release view "${tag}" --json assets --jq '.assets | length')"
if [[ "${uploaded}" -ne "${asset_count}" ]]; then
	echo "nightly release has ${uploaded} assets, expected ${asset_count}" >&2
	exit 1
fi
echo "Published nightly release ${tag} with ${asset_count} assets"
