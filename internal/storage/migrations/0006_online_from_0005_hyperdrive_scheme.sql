ALTER TABLE krun_worker_hyperdrive_configs
 ADD COLUMN IF NOT EXISTS scheme text NOT NULL DEFAULT 'postgresql' CHECK (scheme IN ('postgresql','mysql'));
