ALTER TABLE articles ADD COLUMN IF NOT EXISTS indexed_version bigint NOT NULL DEFAULT 0;
ALTER TABLE articles DROP CONSTRAINT IF EXISTS articles_indexed_version_check;
ALTER TABLE articles ADD CONSTRAINT articles_indexed_version_check CHECK (indexed_version >= 0 AND indexed_version <= version);
