#!/usr/bin/env bash
# Run in the release checkout after fetching main and tags.
set -euo pipefail
tag=${1:?expected tag name}
commit=${2:?expected commit}
ref="refs/tags/$tag"
signers=$(mktemp)
trap 'rm -f "$signers"' EXIT
git show origin/main:.github/release-signers > "$signers"

# Check the signed object's own name and direct target. A ref can be moved
# to an already signed object whose embedded version is different.
[[ $(git cat-file -t "$ref") == tag ]]
[[ $(git for-each-ref --format='%(tag)' "$ref") == "$tag" ]]
[[ $(git for-each-ref --format='%(*objecttype)' "$ref") == commit ]]
[[ $(git rev-parse "$ref^{commit}") == "$(git rev-parse "$commit^{commit}")" ]]
git merge-base --is-ancestor "$ref^{commit}" origin/main
[[ $(git for-each-ref --format='%(contents:signature)' "$ref") == '-----BEGIN SSH SIGNATURE-----'* ]]
git -c gpg.ssh.allowedSignersFile="$signers" verify-tag "$ref"
