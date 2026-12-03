package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"

	_ "modernc.org/sqlite"
)

var (
	ErrUnauthorized = errors.New("invalid credential or enrollment ticket")
	ErrNotFound     = errors.New("not found")
	ErrConflict     = errors.New("request conflicts with the current state")
)

type Store struct {
	db *sql.DB
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "hub.db"))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := initialize(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("initialize database: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func initialize(db *sql.DB) error {
	if _, err := db.Exec(schema); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, migration := range []struct{ table, column, statement string }{
		{"runners", "tools", "ALTER TABLE runners ADD COLUMN tools BLOB NOT NULL DEFAULT '[]'"},
		{"jobs", "tool_input", "ALTER TABLE jobs ADD COLUMN tool_input BLOB"},
	} {
		var found int
		if err := tx.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", migration.table, migration.column).Scan(&found); err != nil {
			return err
		}
		if found == 0 {
			if _, err := tx.Exec(migration.statement); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

const schema = `
PRAGMA busy_timeout = 5000;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = FULL;
CREATE TABLE IF NOT EXISTS runners (
	id TEXT PRIMARY KEY,
	secret TEXT NOT NULL UNIQUE,
	machine TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL DEFAULT '',
	platform BLOB NOT NULL DEFAULT '{}',
	version TEXT NOT NULL DEFAULT '',
	seen_at INTEGER NOT NULL DEFAULT 0,
	ready INTEGER NOT NULL DEFAULT 0,
	actions BLOB NOT NULL DEFAULT '[]',
	tools BLOB NOT NULL DEFAULT '[]',
	update_state BLOB NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS tickets (
	hash TEXT PRIMARY KEY,
	expires INTEGER NOT NULL,
	used_by TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS samples (
	runner_id TEXT NOT NULL,
	at INTEGER NOT NULL,
	data BLOB NOT NULL,
	PRIMARY KEY (runner_id, at)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS samples_at ON samples(at);
CREATE TABLE IF NOT EXISTS jobs (
	seq INTEGER PRIMARY KEY,
	id TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	mode TEXT NOT NULL,
	reference_id TEXT NOT NULL,
	runner_id TEXT NOT NULL,
	pool TEXT NOT NULL,
	action TEXT NOT NULL,
	revision TEXT NOT NULL,
	match_key TEXT NOT NULL,
	machine TEXT NOT NULL DEFAULT '',
	target TEXT NOT NULL,
	status TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	started_at INTEGER NOT NULL DEFAULT 0,
	finished_at INTEGER NOT NULL DEFAULT 0,
	tool_input BLOB,
	result BLOB
);
CREATE UNIQUE INDEX IF NOT EXISTS jobs_active_machine ON jobs(machine) WHERE status = 'running';
CREATE UNIQUE INDEX IF NOT EXISTS jobs_active_runner ON jobs(runner_id) WHERE status = 'running';
CREATE INDEX IF NOT EXISTS jobs_direct_queue ON jobs(runner_id, seq) WHERE status = 'queued' AND mode = 'direct';
CREATE INDEX IF NOT EXISTS jobs_pool_queue ON jobs(match_key, seq) WHERE status = 'queued' AND mode = 'pool';
`

type Ticket struct {
	Token   string `json:"token"`
	Expires int64  `json:"expires_at"`
}

func (s *Store) NewTicket(ctx context.Context) (Ticket, error) {
	ticket := Ticket{Token: local.Random(32), Expires: time.Now().Add(30 * time.Minute).UnixMilli()}
	_, err := s.db.ExecContext(ctx, "INSERT INTO tickets(hash, expires) VALUES(?, ?)",
		local.Hash(ticket.Token), ticket.Expires)
	return ticket, err
}

func (s *Store) Enroll(ctx context.Context, input model.Enroll) error {
	if !model.ValidID(input.ID) || !model.ValidHash(input.Secret) || !model.ValidHash(input.Ticket) {
		return ErrUnauthorized
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ticketHash, secretHash := local.Hash(input.Ticket), local.Hash(input.Secret)
	var expires int64
	var used string
	err = tx.QueryRowContext(ctx, "SELECT expires, used_by FROM tickets WHERE hash = ?", ticketHash).Scan(&expires, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrUnauthorized
	}
	if err != nil {
		return err
	}
	if used != "" {
		if used != input.ID {
			return ErrUnauthorized
		}
		var stored string
		if err := tx.QueryRowContext(ctx, "SELECT secret FROM runners WHERE id = ?", used).Scan(&stored); err != nil {
			return err
		}
		if stored == secretHash {
			return nil
		}
		return ErrUnauthorized
	}
	if expires < time.Now().UnixMilli() {
		return ErrUnauthorized
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO runners(id, secret) VALUES(?, ?) ON CONFLICT DO NOTHING", input.ID, secretHash)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, "UPDATE tickets SET used_by = ? WHERE hash = ?", input.ID, ticketHash); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Sync(ctx context.Context, token string, input model.Sync) (model.SyncReply, error) {
	var reply model.SyncReply
	if !model.ValidHash(token) {
		return reply, ErrUnauthorized
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return reply, err
	}
	defer tx.Rollback()

	var id, machine string
	err = tx.QueryRowContext(ctx, "SELECT id, machine FROM runners WHERE secret = ?", local.Hash(token)).Scan(&id, &machine)
	if errors.Is(err, sql.ErrNoRows) {
		return reply, ErrUnauthorized
	}
	if err != nil {
		return reply, err
	}
	if machine != "" && machine != input.Machine {
		return reply, fmt.Errorf("%w: the credential belongs to another machine", ErrConflict)
	}

	now := time.Now().UnixMilli()
	if err := saveSync(ctx, tx, id, now, input); err != nil {
		return reply, err
	}
	if input.Result != nil {
		if err := finish(ctx, tx, id, now, *input.Result); err != nil {
			return reply, err
		}
		reply.Ack = input.Result.ID
	}
	if input.Ready {
		reply.Job, err = claim(ctx, tx, id, now, input)
		if err != nil {
			return reply, err
		}
	}
	return reply, tx.Commit()
}

func saveSync(ctx context.Context, tx *sql.Tx, id string, now int64, input model.Sync) error {
	platform, err := json.Marshal(input.Platform)
	if err != nil {
		return err
	}
	actions, err := json.Marshal(input.Actions)
	if err != nil {
		return err
	}
	tools, err := json.Marshal(input.Tools)
	if err != nil {
		return err
	}
	update, err := json.Marshal(input.Update)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE runners SET machine = ?, name = ?, platform = ?, version = ?,
		seen_at = ?, ready = ?, actions = ?, tools = ?, update_state = ? WHERE id = ?`,
		input.Machine, input.Name, platform, input.Version, now, input.Ready, actions, tools, update, id)
	if err != nil || input.Sample == nil {
		return err
	}
	sample := *input.Sample
	if sample.At < now-(24*time.Hour).Milliseconds() || sample.At > now+(5*time.Minute).Milliseconds() {
		sample.At = now
	}
	data, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO samples(runner_id, at, data) VALUES(?, ?, ?) ON CONFLICT DO NOTHING`,
		id, sample.At, data)
	return err
}

const runnerSelect = `SELECT r.id, r.machine, r.name, r.platform, r.version, r.seen_at, r.ready, r.actions, r.tools, r.update_state,
	(SELECT data FROM samples WHERE runner_id = r.id ORDER BY at DESC LIMIT 1),
	EXISTS(SELECT 1 FROM jobs j WHERE j.machine = r.machine AND j.status = 'running'),
	EXISTS(SELECT 1 FROM jobs j WHERE j.runner_id = r.id AND j.kind = 'update' AND j.status IN ('queued', 'running'))
	FROM runners r WHERE r.seen_at > 0`

type scanner interface {
	Scan(...any) error
}

func scanRunner(row scanner) (model.Runner, error) {
	var r model.Runner
	var platform, actions, tools, update, sample []byte
	var ready, occupied bool
	err := row.Scan(&r.ID, &r.Machine, &r.Name, &platform, &r.Version, &r.SeenAt, &ready,
		&actions, &tools, &update, &sample, &occupied, &r.UpdateQueued)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if err := errors.Join(json.Unmarshal(platform, &r.Platform), json.Unmarshal(actions, &r.Actions),
		json.Unmarshal(tools, &r.Tools), json.Unmarshal(update, &r.Update)); err != nil {
		return r, err
	}
	if sample != nil {
		if err := json.Unmarshal(sample, &r.Metrics); err != nil {
			return r, err
		}
	}
	r.Online = r.SeenAt >= time.Now().Add(-model.OnlineWindow).UnixMilli()
	r.Busy = occupied || r.Online && !ready
	return r, nil
}

func (s *Store) Runners(ctx context.Context) ([]model.Runner, error) {
	rows, err := s.db.QueryContext(ctx, runnerSelect+" ORDER BY r.name, r.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.Runner, 0)
	for rows.Next() {
		runner, err := scanRunner(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, runner)
	}
	return result, rows.Err()
}

func (s *Store) History(ctx context.Context, id string, limit int) ([]model.Sample, error) {
	var exists bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM runners WHERE id = ? AND seen_at > 0)", id).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, ErrNotFound
	}
	rows, err := s.db.QueryContext(ctx, `SELECT data FROM
		(SELECT at, data FROM samples WHERE runner_id = ? ORDER BY at DESC LIMIT ?) ORDER BY at`, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]model.Sample, 0, limit)
	for rows.Next() {
		var data []byte
		var sample model.Sample
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &sample); err != nil {
			return nil, err
		}
		result = append(result, sample)
	}
	return result, rows.Err()
}

func (s *Store) Prune(ctx context.Context) error {
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	_, err := s.db.ExecContext(ctx, "DELETE FROM samples WHERE at < ?", cutoff)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM tickets WHERE expires < ? AND used_by = ''", cutoff)
	return err
}
