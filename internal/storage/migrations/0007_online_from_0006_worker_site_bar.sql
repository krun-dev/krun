ALTER TABLE krun_workers ADD COLUMN IF NOT EXISTS site_bar_disabled boolean NOT NULL DEFAULT false;
ALTER TABLE worker_runtime_bindings ADD COLUMN IF NOT EXISTS site_bar_disabled boolean NOT NULL DEFAULT false;
