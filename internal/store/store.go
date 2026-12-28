// Package store keeps the index in Postgres.
package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// version of the tables. The index can be made again at any time, so there are
// no migrations: if the version is an older one, the tables are made new.
const version = 2

// space is the schema that holds the tables. Nothing else in the database is
// touched.
const space = "crossripple"

// A Store is a connection to the index.
type Store struct {
	*pgxpool.Pool
	// Vectors says whether the database can store embeddings.
	Vectors bool
}

// Open connects and makes the tables if needed.
func Open(ctx context.Context, url string) (*Store, error) {
	c, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	c.ConnConfig.RuntimeParams["search_path"] = space + ",public"
	c.ConnConfig.RuntimeParams["application_name"] = "crossripple"
	pool, err := pgxpool.NewWithConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	s := &Store{Pool: pool, Vectors: true}
	if err := s.setup(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) setup(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('crossripple schema'))`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector WITH SCHEMA public`); err != nil {
			return fmt.Errorf("the database needs the pgvector extension: %w", err)
		}
		var have int
		err := tx.QueryRow(ctx, `SELECT coalesce((SELECT obj_description(oid, 'pg_namespace')::int FROM pg_namespace WHERE nspname = $1), 0)`, space).Scan(&have)
		if err != nil || have == version {
			return err
		}
		if have > version {
			return fmt.Errorf("a newer crossripple made this index (version %d, this one knows %d), so this program must be updated", have, version)
		}
		_, err = tx.Exec(ctx, fmt.Sprintf(`DROP SCHEMA IF EXISTS %[1]s CASCADE; CREATE SCHEMA %[1]s; COMMENT ON SCHEMA %[1]s IS '%[2]d'; SET LOCAL search_path = %[1]s, public;`, space, version)+schema)
		return err
	})
}

// ErrNotFound says that something is not in the index.
var ErrNotFound = errors.New("not found")

// A Repo is a repository in the index.
type Repo struct {
	Name     string `json:"name"`
	Root     string `json:"-"`
	Files    int    `json:"files"`
	Symbols  int    `json:"symbols"`
	Provides int    `json:"provides"`
	Uses     int    `json:"uses"`
}

// Repos lists the repositories. A nil list of names means all of them.
func (s *Store) Repos(ctx context.Context, allowed []string) ([]Repo, error) {
	rows, err := s.Query(ctx, `SELECT name, root,
		(SELECT count(*) FROM file WHERE repo_id = r.id), (SELECT count(*) FROM symbol WHERE repo_id = r.id),
		(SELECT count(*) FROM link WHERE repo_id = r.id AND role = 'provides'), (SELECT count(*) FROM link WHERE repo_id = r.id AND role = 'uses')
		FROM repo r WHERE $1::text[] IS NULL OR name = ANY($1) ORDER BY name`, allowed)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r Repo, err error) {
		err = row.Scan(&r.Name, &r.Root, &r.Files, &r.Symbols, &r.Provides, &r.Uses)
		return r, err
	})
}

// Remove deletes a repository from the index.
func (s *Store) Remove(ctx context.Context, name string) error {
	t, err := s.Exec(ctx, `DELETE FROM repo WHERE name = $1`, name)
	if err == nil && t.RowsAffected() == 0 {
		err = fmt.Errorf("repository %q: %w", name, ErrNotFound)
	}
	return err
}
