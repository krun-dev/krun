-- NULL expires_at identifies the current credential. The API Key row owns the key-wide expiry and revocation.
CREATE TABLE krun_api_key_credentials (
    key_id     text NOT NULL,
    hash       text NOT NULL,
    expires_at timestamptz,
    PRIMARY KEY (key_id, hash)
);

INSERT INTO krun_api_key_credentials (key_id, hash)
SELECT key_id, hash FROM krun_api_key_hashes;

-- If the same key and hash occur in both tables, keep the current credential.
INSERT INTO krun_api_key_credentials (key_id, hash, expires_at)
SELECT key_id, hash, expires_at FROM krun_previous_key_credentials
ON CONFLICT (key_id, hash) DO NOTHING;

CREATE UNIQUE INDEX krun_api_key_credentials_current ON krun_api_key_credentials (key_id) WHERE expires_at IS NULL;
CREATE INDEX krun_api_key_credentials_hash ON krun_api_key_credentials (hash);
CREATE INDEX krun_api_key_credentials_expiry ON krun_api_key_credentials (expires_at) WHERE expires_at IS NOT NULL;

DROP TABLE krun_previous_key_credentials;
DROP TABLE krun_api_key_hashes;
