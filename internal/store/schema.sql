CREATE TABLE repo (
  id         bigserial PRIMARY KEY,
  name       text NOT NULL UNIQUE,
  root       text NOT NULL,             -- the folder on this computer
  version    text NOT NULL DEFAULT '',  -- of the program that read it
  consts     text NOT NULL DEFAULT '',  -- hash of all constants
  remotes    text[] NOT NULL DEFAULT '{}', -- as owner/name in small letters, and the folder of git
  prefix     text NOT NULL DEFAULT '',  -- the folder below the top of the clone
  indexed_at timestamptz
);

CREATE TABLE file (
  id      bigserial PRIMARY KEY,
  repo_id bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  path    text NOT NULL,
  hash    text NOT NULL,
  lang    text NOT NULL,
  service text NOT NULL,                -- the program that the file is a part of
  test    boolean NOT NULL,
  doc     boolean NOT NULL,             -- written for people
  thread  boolean NOT NULL,             -- a discussion, such as an issue
  UNIQUE (repo_id, path)
);

-- Constants, as other files use them in their endpoints and topics.
CREATE TABLE const (
  file_id bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  owner   text NOT NULL,
  name    text NOT NULL,
  value   text NOT NULL
);
CREATE INDEX const_file ON const (file_id);

CREATE TABLE symbol (
  id         bigserial PRIMARY KEY,
  file_id    bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  repo_id    bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  kind       text NOT NULL,
  name       text NOT NULL,
  full_name  text NOT NULL,
  signature  text NOT NULL,
  start_line int NOT NULL,
  end_line   int NOT NULL
);
CREATE INDEX symbol_file ON symbol (file_id);
CREATE INDEX symbol_name ON symbol (repo_id, name);
CREATE INDEX symbol_lower ON symbol (lower(name));

-- A call of a function in the same repository, by its name.
CREATE TABLE call (
  file_id   bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  symbol_id bigint NOT NULL REFERENCES symbol ON DELETE CASCADE,
  name      text NOT NULL,
  receiver  text NOT NULL,
  line      int NOT NULL
);
CREATE INDEX call_name ON call (name);
CREATE INDEX call_symbol ON call (symbol_id);
CREATE INDEX call_file ON call (file_id);

-- A place that has a role in a contract between programs. Places are not joined
-- here, so repositories can come in any order.
CREATE TABLE link (
  id        bigserial PRIMARY KEY,
  file_id   bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  repo_id   bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  symbol_id bigint REFERENCES symbol ON DELETE SET NULL,
  symbol    text NOT NULL,
  kind      text NOT NULL,
  role      text NOT NULL,
  key       text NOT NULL,
  method    text NOT NULL,
  path      text NOT NULL,
  host      text NOT NULL,
  open      boolean NOT NULL,
  target    text NOT NULL,
  line      int NOT NULL,
  rule      text NOT NULL
);
CREATE INDEX link_file ON link (file_id);
CREATE INDEX link_repo ON link (repo_id);

-- A pull request that changed files, or will, or a commit. Its repository in the index is not
-- the one of the code, but has the same remote.
CREATE TABLE pull (
  file_id bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  repo_id bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  commit  boolean NOT NULL,
  number  bigint NOT NULL,              -- or the time of a commit, in seconds
  title   text NOT NULL,
  status  text NOT NULL,
  paths   text[] NOT NULL
);
CREATE INDEX pull_file ON pull (file_id);
CREATE INDEX pull_paths ON pull USING gin (paths);

-- An issue, a pull request or a page, which other files can name by its key.
CREATE TABLE subject (
  file_id bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  key     text NOT NULL,                -- such as PAY-12 or acme/orders#12
  title   text NOT NULL,
  status  text NOT NULL
);
CREATE INDEX subject_file ON subject (file_id);
CREATE INDEX subject_key ON subject (lower(key));

-- What a document names: an endpoint, a name that a function, a topic or a gRPC
-- method can have, or, also in code, the key of a subject in small letters. It is compared with the code when a question comes.
CREATE TABLE mention (
  file_id bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  repo_id bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  kind    text NOT NULL,
  key     text NOT NULL,
  method  text NOT NULL,
  path    text NOT NULL,
  line    int NOT NULL,
  title   text NOT NULL                 -- the headings above it
);
CREATE INDEX mention_file ON mention (file_id);
CREATE INDEX mention_repo ON mention (repo_id);
CREATE INDEX mention_key ON mention (kind, key);

CREATE TABLE chunk (
  id         bigserial PRIMARY KEY,
  file_id    bigint NOT NULL REFERENCES file ON DELETE CASCADE,
  repo_id    bigint NOT NULL REFERENCES repo ON DELETE CASCADE,
  symbol_id  bigint REFERENCES symbol ON DELETE SET NULL,
  title      text NOT NULL,
  start_line int NOT NULL,
  end_line   int NOT NULL,
  text       text NOT NULL,
  hash       text NOT NULL,             -- of what a model gets to see
  embed      boolean NOT NULL,          -- false for noise
  doc        boolean NOT NULL,          -- as in file
  words      tsvector NOT NULL
);
CREATE INDEX chunk_file ON chunk (file_id);
CREATE INDEX chunk_repo ON chunk (repo_id);
CREATE INDEX chunk_hash ON chunk (hash);
CREATE INDEX chunk_words ON chunk USING gin (words);

-- Vectors have their own table: the same text is embedded once, also after it
-- was moved or a repository was removed and added again.
CREATE TABLE vector (
  model  text NOT NULL,
  hash   text NOT NULL,
  vector halfvec NOT NULL,
  PRIMARY KEY (model, hash)
);
