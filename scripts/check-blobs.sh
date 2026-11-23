#!/usr/bin/env bash
# Fail if the repo would carry a binary or a bulk file.
#
# Checks every file in the index (so it works as a pre-commit hook and in CI),
# every file of the working tree git would pick up (tracked files as they are
# on disk, staged or not, and untracked files that are not ignored: a
# regenerated file over the cap fails before `git add`, not at commit time)
# and, when BASE is set, every blob introduced by the commits in BASE..HEAD,
# so a binary added and then deleted on a branch is still caught before merge.
# A file over WARN_PERCENT (80) % of the cap is listed as a warning, which
# never fails the check.
#
# Binary means git's own detection (i/-text in the index, w/-text in the
# working tree). Bulk means over MAX_BYTES. Symlinks and deleted files are
# skipped in the working tree (git stores a link as its target's name).
# Database builds, models and dist/ output belong in ./data, the model cache
# or the bucket, never in git (see .gitignore).
set -euo pipefail

MAX_BYTES=${MAX_BYTES:-524288} # 512 KiB
WARN_PERCENT=${WARN_PERCENT:-80}
WARN_BYTES=$((MAX_BYTES * WARN_PERCENT / 100))
# Paths allowed to be binary or large, one extended regex per line.
ALLOW='^$'

fail=0
# Paths already reported, so the working-tree pass does not repeat them.
seen=$(mktemp)
trap 'rm -f "$seen"' EXIT

# Binary files in the index.
while IFS= read -r path; do
	[[ $path =~ $ALLOW ]] && continue
	echo "binary file: $path" >&2
	printf '%s\n' "$path" >>"$seen"
	fail=1
done < <(git ls-files --eol | awk -F'\t' '$1 ~ /^i\/-text/ {print $2}')

# Large files in the index.
while read -r size path; do
	[[ $path =~ $ALLOW ]] && continue
	echo "file over $MAX_BYTES bytes: $path ($size bytes)" >&2
	printf '%s\n' "$path" >>"$seen"
	fail=1
done < <(git ls-files -s | awk '{print $2"\t"$4}' |
	while IFS=$'\t' read -r sha path; do
		printf '%s %s\n' "$(git cat-file -s "$sha")" "$path"
	done | awk -v max="$MAX_BYTES" '$1 > max')

# The working tree: tracked files as they are on disk and untracked files
# that are not ignored, which the index passes above cannot see until they
# are staged.
while IFS= read -r -d '' entry; do
	path=${entry#*$'\t'}
	info=${entry%%$'\t'*}
	[[ -f $path && ! -L $path ]] || continue
	[[ $path =~ $ALLOW ]] && continue
	grep -Fxq -- "$path" "$seen" && continue
	if [[ $info == *w/-text* ]]; then
		echo "binary file in the working tree: $path" >&2
		fail=1
		continue
	fi
	size=$(wc -c <"$path")
	size=$((size + 0))
	if ((size > MAX_BYTES)); then
		echo "file over $MAX_BYTES bytes in the working tree: $path ($size bytes)" >&2
		fail=1
	elif ((size > WARN_BYTES)); then
		echo "warning: $path is $size bytes, $((size * 100 / MAX_BYTES)) % of the $MAX_BYTES-byte cap" >&2
	fi
done < <(git ls-files -z --eol --cached --others --exclude-standard)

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
