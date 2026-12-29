// Package store keeps the index in Postgres.
package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// version of the tables. The index can be made again at any time, so there are
// no migrations: if the version is an older one, the tables are made new.
const version = 6

// space is the schema that holds the tables. Nothing else in the database is
// touched.
const space = "crossripple"

// A Store is a connection to the index.
type Store struct {
	*pgxpool.Pool
	// Vectors says whether the database can store embeddings.
	Vectors bool
	tx      pgx.Tx // of Try
}

// Try gives a store to do whose changes only do can see. They are never kept,
// and what others change in the meantime is not seen.
func (s *Store) Try(ctx context.Context, do func(*Store) error) error {
	tx, err := s.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck // the connection is closed then
	return do(&Store{Pool: s.Pool, Vectors: s.Vectors, tx: tx})
}

// Begin starts a transaction, or a part of the one of Try.
func (s *Store) Begin(ctx context.Context) (pgx.Tx, error) {
	if s.tx != nil {
		return s.tx.Begin(ctx)
	}
	return s.Pool.Begin(ctx)
}

// Query is the one of the pool, or of Try.
func (s *Store) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if s.tx != nil {
		return s.tx.Query(ctx, sql, args...)
	}
	return s.Pool.Query(ctx, sql, args...)
}

// QueryRow is the one of the pool, or of Try.
func (s *Store) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if s.tx != nil {
		return s.tx.QueryRow(ctx, sql, args...)
	}
	return s.Pool.QueryRow(ctx, sql, args...)
}

// Exec is the one of the pool, or of Try.
func (s *Store) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if s.tx != nil {
		return s.tx.Exec(ctx, sql, args...)
	}
	return s.Pool.Exec(ctx, sql, args...)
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
	Docs     int    `json:"documents"` // of the files
	Symbols  int    `json:"symbols"`
	Provides int    `json:"provides"`
	Uses     int    `json:"uses"`
}

// Repos lists the repositories. A nil list of names means all of them.
func (s *Store) Repos(ctx context.Context, allowed []string) ([]Repo, error) {
	rows, err := s.Query(ctx, `SELECT name, root,
		(SELECT count(*) FROM file WHERE repo_id = r.id), (SELECT count(*) FROM file WHERE repo_id = r.id AND doc), (SELECT count(*) FROM symbol WHERE repo_id = r.id),
		(SELECT count(*) FROM link WHERE repo_id = r.id AND role = 'provides'), (SELECT count(*) FROM link WHERE repo_id = r.id AND role = 'uses')
		FROM repo r WHERE $1::text[] IS NULL OR name = ANY($1) ORDER BY name`, allowed)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (r Repo, err error) {
		err = row.Scan(&r.Name, &r.Root, &r.Files, &r.Docs, &r.Symbols, &r.Provides, &r.Uses)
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
