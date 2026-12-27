-- Only an empty Blog database can switch identities. Hold the locks through
-- the schema change so a legacy writer cannot add data after this check.
DO $migration$
BEGIN
  LOCK TABLE users, articles, article_images, article_operations, article_types, tags
    IN ACCESS EXCLUSIVE MODE;
  IF EXISTS (SELECT FROM users) OR EXISTS (SELECT FROM articles)
    OR EXISTS (SELECT FROM article_images) OR EXISTS (SELECT FROM article_operations)
    OR EXISTS (SELECT FROM article_types) OR EXISTS (SELECT FROM tags) THEN
    RAISE EXCEPTION 'IAM cutover requires a new, empty Blog database';
  END IF;

  ALTER TABLE users
    DROP COLUMN IF EXISTS username,
    DROP COLUMN IF EXISTS password_hash,
    DROP COLUMN IF EXISTS is_active,
    ADD COLUMN IF NOT EXISTS iam_issuer text NOT NULL
      CONSTRAINT users_iam_issuer_check CHECK (btrim(iam_issuer) <> ''),
    ADD COLUMN IF NOT EXISTS iam_user_id uuid NOT NULL
      CONSTRAINT users_iam_user_id_check CHECK (iam_user_id <> '00000000-0000-0000-0000-000000000000');
  CREATE UNIQUE INDEX IF NOT EXISTS users_iam_identity_idx ON users (iam_issuer, iam_user_id);

  ALTER TABLE articles ADD COLUMN IF NOT EXISTS author_id varchar(32) NOT NULL
    CONSTRAINT articles_author_id_fkey REFERENCES users (id) ON DELETE RESTRICT;
END
$migration$;
