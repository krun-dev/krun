-- Online idempotent cleanup to collapse legacy per-file rows in
-- worker_asset_objects into O(1) prefix markers (2 rows per artifact: pub/ and int/).
-- Safe to run online after deploying the new control plane; does not touch S3 objects.
BEGIN;

INSERT INTO worker_asset_objects (object_key, artifact_id)
SELECT DISTINCT
  regexp_replace(object_key, '^((?:pub|int)/[^/]+/[^/]+/[0-9a-f]{64}/).*$', '\1') AS prefix_key,
  artifact_id
FROM worker_asset_objects
WHERE right(object_key, 1) <> '/'
  AND object_key ~ '^(pub|int)/[^/]+/[^/]+/[0-9a-f]{64}/.+'
ON CONFLICT (object_key) DO NOTHING;

DELETE FROM worker_asset_objects
WHERE right(object_key, 1) <> '/'
  AND object_key ~ '^(pub|int)/[^/]+/[^/]+/[0-9a-f]{64}/.+';

COMMIT;
