ALTER TABLE articles DROP CONSTRAINT IF EXISTS articles_indexed_version_check;
ALTER TABLE articles DROP COLUMN IF EXISTS indexed_version;
