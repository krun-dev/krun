ALTER TABLE krun_workers ADD COLUMN IF NOT EXISTS script_settings jsonb NOT NULL DEFAULT '{}'::jsonb;
