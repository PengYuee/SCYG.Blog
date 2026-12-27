CREATE TABLE users (
  id varchar(32) PRIMARY KEY
    CONSTRAINT users_id_check CHECK (id ~ '^[0-9a-f]{32}$'),
  username varchar(64) NOT NULL,
  password_hash varchar(255) NOT NULL,
  is_active boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NULL,
  CONSTRAINT users_username_check CHECK (length(username) BETWEEN 1 AND 64),
  CONSTRAINT users_password_hash_check CHECK (length(password_hash) > 0)
);

CREATE UNIQUE INDEX users_username_idx ON users (username);
