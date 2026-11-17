#!/usr/bin/env bash
# Fail if the repo would carry a binary or a bulk file.
#
# Checks every file in the index (so it works as a pre-commit hook and in CI)
# and, when BASE is set, every blob introduced by the commits in BASE..HEAD,
# so a binary added and then deleted on a branch is still caught before merge.
#
# Binary means git's own detection (i/-text). Bulk means over MAX_BYTES.
# Database builds, models and dist/ output belong in ./data, the model cache
# or the bucket, never in git (see .gitignore).
set -euo pipefail

MAX_BYTES=${MAX_BYTES:-524288} # 512 KiB
# Paths allowed to be binary or large, one extended regex per line.
ALLOW='^$'

fail=0

# Binary files in the index.
while IFS= read -r path; do
	[[ $path =~ $ALLOW ]] && continue
	echo "binary file: $path" >&2
	fail=1
done < <(git ls-files --eol | awk -F'\t' '$1 ~ /^i\/-text/ {print $2}')

# Large files in the index.
while read -r size path; do
	[[ $path =~ $ALLOW ]] && continue
	echo "file over $MAX_BYTES bytes: $path ($size bytes)" >&2
	fail=1
done < <(git ls-files -s | awk '{print $2"\t"$4}' |
	while IFS=$'\t' read -r sha path; do
		printf '%s %s\n' "$(git cat-file -s "$sha")" "$path"
	done | awk -v max="$MAX_BYTES" '$1 > max')

# Large blobs anywhere in the branch's new commits.
if [[ -n ${BASE:-} ]]; then
	while read -r size path; do
		[[ $path =~ $ALLOW ]] && continue
		echo "commit in $BASE..HEAD adds a blob over $MAX_BYTES bytes: $path ($size bytes)" >&2
		fail=1
	done < <(git rev-list --objects "$BASE..HEAD" |
		git cat-file --batch-check='%(objecttype) %(objectsize) %(rest)' |
		awk -v max="$MAX_BYTES" '$1 == "blob" && $2 > max {print $2, $3}')
fi

if ((fail)); then
	echo "Binaries and bulk data stay out of git: build into dist/ or ./data, or extend ALLOW in $0 with a reason." >&2
	exit 1
fi
