-- Stop the control plane and serving runtimes before removing the old configuration feed.
DROP TRIGGER workers_config_dirty ON krun_workers;
DROP TRIGGER worker_env_config_dirty ON krun_worker_environments;
DROP TRIGGER worker_domains_config_dirty ON krun_worker_domains;
DROP TRIGGER worker_placements_config_dirty ON krun_worker_placements;
DROP TRIGGER deployment_config_dirty ON krun_worker_deployments;
DROP TRIGGER retained_assets_config_dirty ON krun_worker_retained_assets;
DROP TRIGGER version_url_update_dirty ON krun_worker_versions;
DROP TRIGGER version_url_delete_dirty ON krun_worker_versions;
DROP FUNCTION krun_mark_worker_config_dirty();
DROP TRIGGER resource_config_dirty ON krun_resources;
DROP FUNCTION krun_mark_resource_config_dirty();

CREATE OR REPLACE FUNCTION krun_mark_resource_retention() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF OLD.kind='worker' THEN
  INSERT INTO worker_retention_scopes(worker_id) VALUES(OLD.resource_id)
  ON CONFLICT(worker_id) DO UPDATE SET generation=nextval('worker_dirty_seq');
 END IF;
 RETURN NULL;
END $$;
CREATE OR REPLACE TRIGGER resource_retention AFTER UPDATE OR DELETE ON krun_resources
 FOR EACH ROW EXECUTE FUNCTION krun_mark_resource_retention();

DROP TABLE worker_config_revisions;
DROP TABLE worker_config_routes;
DROP TABLE worker_config_versions;
DROP TABLE worker_config_ops;
DROP TABLE worker_config_dirty;
DROP TABLE worker_config_checkpoints;
DROP TABLE worker_runtime_acks;

ALTER TABLE krun_worker_operations
    DROP COLUMN edge_revision,
    DROP COLUMN edge_pool;

DELETE FROM krun_meta WHERE key IN ('worker_config_head','worker_config_catalogue');

-- Existing installations may never have populated the resource bindings.
INSERT INTO worker_runtime_route_dirty(worker_id)
SELECT worker_id FROM krun_workers
ON CONFLICT(worker_id) DO UPDATE SET generation=worker_runtime_route_dirty.generation+1;
