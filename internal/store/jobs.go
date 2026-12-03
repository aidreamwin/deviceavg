package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"deviceavg/internal/local"
	"deviceavg/internal/model"
)

const jobFields = `id, kind, mode, reference_id, runner_id, pool, action, revision, match_key, machine,
	target, status, created_at, started_at, finished_at`

var ErrInvalidTool = errors.New("invalid tool request")

func scanJob(row scanner) (*model.Job, error) {
	var job model.Job
	var input, data []byte
	err := row.Scan(&job.ID, &job.Kind, &job.Mode, &job.Reference, &job.RunnerID, &job.Pool, &job.Action,
		&job.Revision, &job.MatchKey, &job.Machine, &job.Target, &job.Status, &job.Created, &job.Started, &job.Finished, &input, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if input != nil {
		if err := json.Unmarshal(input, &job.ToolInput); err != nil {
			return nil, err
		}
	}
	if data != nil {
		if err := json.Unmarshal(data, &job.Result); err != nil {
			return nil, err
		}
	}
	return &job, nil
}

func (s *Store) Job(ctx context.Context, id string) (*model.Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, "SELECT "+jobFields+", NULL, result FROM jobs WHERE id = ?", id))
}

func (s *Store) Jobs(ctx context.Context, limit int, before, status string) ([]*model.Job, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+jobFields+`, NULL, NULL FROM jobs
		WHERE (? = '' OR status = ?) AND (? = '' OR seq < (SELECT seq FROM jobs WHERE id = ?))
		ORDER BY seq DESC LIMIT ?`, status, status, before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make([]*model.Job, 0, limit)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

func (s *Store) AddJob(ctx context.Context, runnerID, kind, mode, actionID, target string) (*model.Job, error) {
	return s.addJob(ctx, runnerID, kind, mode, actionID, target, nil)
}

func (s *Store) AddToolJob(ctx context.Context, runnerID, name string, input model.ToolInput) (*model.Job, error) {
	if !model.ValidID(runnerID) {
		return nil, fmt.Errorf("%w: invalid runner id", ErrInvalidTool)
	}
	if err := input.Validate(name); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTool, err)
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	return s.addJob(ctx, runnerID, model.Tool, model.Direct, name, "", data)
}

func (s *Store) addJob(ctx context.Context, runnerID, kind, mode, actionID, target string, input []byte) (*model.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	runner, err := scanRunner(tx.QueryRowContext(ctx, runnerSelect+" AND r.id = ?", runnerID))
	if err != nil {
		return nil, err
	}

	job := &model.Job{
		ID: local.Random(12), Reference: runner.ID, RunnerID: runner.ID, Kind: kind, Mode: mode,
		Pool: runner.Platform.Pool, Action: actionID, Target: target, Status: model.Queued,
		Created: time.Now().UnixMilli(),
	}
	switch kind {
	case model.Command:
		action, ok := runner.Action(actionID)
		if !ok {
			return nil, fmt.Errorf("%w: runner does not offer that action", ErrConflict)
		}
		job.Revision = action.Revision
		if mode == model.Pool {
			if !runner.Platform.CanPool() {
				return nil, fmt.Errorf("%w: reference runner needs a pool and complete platform information", ErrConflict)
			}
			job.RunnerID = ""
			job.MatchKey = runner.Platform.MatchKey(action.ID, action.Revision)
		}
	case model.Upgrade:
		if !runner.Online || !runner.Update.Available() || runner.Update.Latest != target {
			return nil, fmt.Errorf("%w: runner has no matching update available", ErrConflict)
		}
		var pending bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM jobs WHERE kind = 'update'
			AND runner_id = ? AND (status = 'queued' OR status = 'running'))`, runnerID).Scan(&pending)
		if err != nil {
			return nil, err
		}
		if pending {
			return nil, fmt.Errorf("%w: runner already has an update queued or running", ErrConflict)
		}
	case model.Tool:
		if !runner.Online || !slices.Contains(runner.Tools, actionID) {
			return nil, fmt.Errorf("%w: selected Runner is offline or does not offer that tool", ErrConflict)
		}
	default:
		return nil, ErrConflict
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO jobs(id, kind, mode, reference_id, runner_id, pool, action,
		revision, match_key, target, status, created_at, tool_input) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.Kind, job.Mode, job.Reference, job.RunnerID, job.Pool, job.Action,
		job.Revision, job.MatchKey, job.Target, job.Status, job.Created, input)
	if err != nil {
		return nil, err
	}
	return job, tx.Commit()
}

func finish(ctx context.Context, tx *sql.Tx, runnerID string, now int64, result model.Result) error {
	var status string
	err := tx.QueryRowContext(ctx, "SELECT status FROM jobs WHERE id = ? AND runner_id = ?", result.ID, runnerID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) || status == model.Queued {
		return fmt.Errorf("%w: task result has no matching assignment", ErrConflict)
	}
	if err != nil || status != model.Running {
		return err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	status = model.Failed
	if result.Success {
		status = model.Succeeded
	}
	_, err = tx.ExecContext(ctx, "UPDATE jobs SET status = ?, finished_at = ?, result = ?, tool_input = NULL WHERE id = ?",
		status, now, data, result.ID)
	return err
}

func claim(ctx context.Context, tx *sql.Tx, id string, now int64, input model.Sync) (*model.Job, error) {
	job, err := scanJob(tx.QueryRowContext(ctx, `SELECT `+jobFields+`, tool_input, NULL FROM jobs WHERE machine = ? AND status = 'running'`, input.Machine))
	if err == nil {
		if job.RunnerID == id {
			if job.Kind == model.Tool && !slices.Contains(input.Tools, job.Action) {
				return nil, finish(ctx, tx, id, now, model.Result{ID: job.ID, ExitCode: -1, Error: "Runner tool is no longer available"})
			}
			return job, nil
		}
		return nil, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	args := []any{id}
	predicate := "(mode = 'direct' AND kind != 'tool' AND runner_id = ?)"
	if len(input.Tools) > 0 {
		params := strings.TrimSuffix(strings.Repeat("?,", len(input.Tools)), ",")
		predicate += " OR (mode = 'direct' AND kind = 'tool' AND runner_id = ? AND action IN (" + params + "))"
		args = append(args, id)
		for _, name := range input.Tools {
			args = append(args, name)
		}
	}
	if input.Platform.CanPool() && len(input.Actions) > 0 {
		params := strings.TrimSuffix(strings.Repeat("?,", len(input.Actions)), ",")
		predicate += " OR (mode = 'pool' AND match_key IN (" + params + "))"
		for _, action := range input.Actions {
			args = append(args, input.Platform.MatchKey(action.ID, action.Revision))
		}
	}
	job, err = scanJob(tx.QueryRowContext(ctx, "SELECT "+jobFields+", tool_input, NULL FROM jobs WHERE status = 'queued' AND ("+predicate+") ORDER BY seq LIMIT 1", args...))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	job.RunnerID, job.Machine, job.Started, job.Status = id, input.Machine, now, model.Running
	_, err = tx.ExecContext(ctx, "UPDATE jobs SET runner_id = ?, machine = ?, started_at = ?, status = ? WHERE id = ?",
		job.RunnerID, job.Machine, job.Started, job.Status, job.ID)
	return job, err
}
