-- Separate site_bar_revision from domains_revision so site-bar toggles do not
-- conflict with concurrent domain or network edits.
ALTER TABLE krun_workers ADD COLUMN IF NOT EXISTS site_bar_revision integer NOT NULL DEFAULT 0;
