#!/bin/bash
# Prints the next release tag. It reads tag names on stdin (one per line)
# and adds one to the patch number of the highest vMAJOR.MINOR.PATCH, or
# prints v0.1.0 when there is none. Other tags (v1.0.0-rc1, notes) are
# ignored. To start a new minor or major version, push that tag yourself
# (git tag v0.2.0 && git push origin v0.2.0); the next merge into main then
# releases v0.2.1.
#
#   git ls-remote --tags --refs origin | sed 's#.*refs/tags/##' | scripts/next-version.sh
set -euo pipefail

found=0
major=0
minor=0
patch=0
while IFS= read -r tag || [ -n "$tag" ]; do
	[[ "$tag" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || continue
	a=$((10#${BASH_REMATCH[1]}))
	b=$((10#${BASH_REMATCH[2]}))
	c=$((10#${BASH_REMATCH[3]}))
	if [ "$found" = 0 ] ||
		[ "$a" -gt "$major" ] ||
		{ [ "$a" -eq "$major" ] && [ "$b" -gt "$minor" ]; } ||
		{ [ "$a" -eq "$major" ] && [ "$b" -eq "$minor" ] && [ "$c" -gt "$patch" ]; }; then
		found=1
		major=$a
		minor=$b
		patch=$c
	fi
done

if [ "$found" = 0 ]; then
	echo v0.1.0
else
	echo "v$major.$minor.$((patch + 1))"
fi
