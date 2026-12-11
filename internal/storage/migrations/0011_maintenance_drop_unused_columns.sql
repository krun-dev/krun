-- Run during a maintenance window. Earlier binaries use some of these columns.
ALTER TABLE krun_users
    DROP COLUMN created_at,
    DROP COLUMN updated_at;

ALTER TABLE krun_members
    DROP COLUMN created_at;

ALTER TABLE krun_org_invitation_redemptions
    DROP COLUMN joined_at;

ALTER TABLE worker_asset_objects
    DROP COLUMN created_at;

CREATE OR REPLACE FUNCTION krun_runtime_touch(k text, id text, removed boolean DEFAULT false, recreated boolean DEFAULT false) RETURNS void LANGUAGE plpgsql AS $$
DECLARE g bigint;
BEGIN
 IF id='' THEN RETURN; END IF;
 INSERT INTO worker_runtime_generations(kind,resource_id,deleted_at)
 VALUES(k,id,CASE WHEN removed THEN now() END)
 ON CONFLICT(kind,resource_id) DO UPDATE SET generation=worker_runtime_generations.generation+1,
 incarnation=CASE WHEN recreated OR (worker_runtime_generations.deleted_at IS NOT NULL AND NOT removed) THEN replace(gen_random_uuid()::text,'-','') ELSE worker_runtime_generations.incarnation END,
 deleted_at=excluded.deleted_at RETURNING generation INTO g;
 INSERT INTO worker_runtime_notifications(kind,resource_id,generation) VALUES(k,id,g)
 ON CONFLICT(kind,resource_id) DO UPDATE SET generation=excluded.generation,claimed_by='',claimed_at=NULL;
END $$;

ALTER TABLE worker_runtime_generations
    DROP COLUMN changed_at;
