-- A schema rollback must not discard IAM links or infer legacy credentials.
DO $migration$
BEGIN
  LOCK TABLE users, articles, article_images, article_operations, article_types, tags
    IN ACCESS EXCLUSIVE MODE;
  IF EXISTS (SELECT FROM users) OR EXISTS (SELECT FROM articles)
    OR EXISTS (SELECT FROM article_images) OR EXISTS (SELECT FROM article_operations)
    OR EXISTS (SELECT FROM article_types) OR EXISTS (SELECT FROM tags) THEN
    RAISE EXCEPTION 'IAM rollback requires an empty Blog database';
  END IF;

  ALTER TABLE articles DROP COLUMN IF EXISTS author_id;
  ALTER TABLE users
    DROP COLUMN IF EXISTS iam_issuer,
    DROP COLUMN IF EXISTS iam_user_id,
    ADD COLUMN IF NOT EXISTS is_active boolean NOT NULL DEFAULT true,
    ADD COLUMN IF NOT EXISTS username varchar(64) NOT NULL
      CONSTRAINT users_username_check CHECK (length(username) BETWEEN 1 AND 64),
    ADD COLUMN IF NOT EXISTS password_hash varchar(255) NOT NULL
      CONSTRAINT users_password_hash_check CHECK (length(password_hash) > 0);
  CREATE UNIQUE INDEX IF NOT EXISTS users_username_idx ON users (username);
END
$migration$;
