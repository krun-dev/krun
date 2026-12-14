#!/usr/bin/env bash
set -euo pipefail

base_ref="${1:-origin/dev}"
migrations_dir="internal/storage/migrations"

max_version=0
while IFS= read -r path; do
	name="${path##*/}"
	if [[ "$name" =~ ^([0-9]{4})_[a-z0-9_]+\.sql$ ]]; then
		ver=$((10#${BASH_REMATCH[1]}))
		if (( ver > max_version )); then
			max_version=$ver
		fi
	fi
done < <(git ls-tree -r --name-only "$base_ref" -- "$migrations_dir")

failed=0
while IFS=$'\t' read -r status path; do
	[[ -z "$status" ]] && continue
	name="${path##*/}"
	if [[ "$status" != "A" ]]; then
		echo "ERROR: existing migration cannot be modified or deleted ($status): $path" >&2
		echo "       Add a new higher-numbered migration file under $migrations_dir/ instead." >&2
		failed=1
		continue
	fi
	if [[ ! "$name" =~ ^([0-9]{4})_[a-z0-9_]+\.sql$ ]]; then
		echo "ERROR: invalid migration filename: $path (expected NNNN_name.sql)" >&2
		failed=1
		continue
	fi
	ver=$((10#${BASH_REMATCH[1]}))
	if (( ver <= max_version )); then
		echo "ERROR: new migration version $ver ($path) must be greater than base max version $max_version" >&2
		failed=1
		continue
	fi
	max_version=$ver
done < <(git diff --name-status --no-renames "$base_ref"...HEAD -- "$migrations_dir")

if (( failed != 0 )); then
	exit 1
fi

echo "Migration immutability check passed (base=$base_ref, max_version=$max_version)."
