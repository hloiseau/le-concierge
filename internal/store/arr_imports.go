package store

import (
	"context"
	"time"
)

// Additive, like the Seerr receipt table, so an image rollback remains possible.
const importCasesSchema = `
CREATE TABLE IF NOT EXISTS eris_import_cases (
 scope TEXT NOT NULL, transfer TEXT NOT NULL, service TEXT NOT NULL, queue_id INTEGER NOT NULL,
 request_id INTEGER NOT NULL, media_id INTEGER NOT NULL, item_id INTEGER NOT NULL,
 external_id INTEGER NOT NULL, episode_id INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('sending','queued','review','present','withdrawn')),
 reason TEXT NOT NULL, command_id INTEGER NOT NULL DEFAULT 0, issue_id INTEGER NOT NULL DEFAULT 0,
 updated_at INTEGER NOT NULL, PRIMARY KEY(scope,transfer)
);
CREATE INDEX IF NOT EXISTS eris_import_state ON eris_import_cases(scope,state);`

type ImportCase struct {
	Scope, Transfer, Service, State, Reason                                        string
	QueueID, RequestID, MediaID, ItemID, ExternalID, EpisodeID, CommandID, IssueID int64
	Updated                                                                        int64
}

// Commit before any external POST. Only the caller that inserted may send.
func (s *Store) NewImportCase(ctx context.Context, row ImportCase) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO eris_import_cases
 (scope,transfer,service,queue_id,request_id,media_id,item_id,external_id,episode_id,state,reason,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(scope,transfer) DO NOTHING`,
		row.Scope, row.Transfer, row.Service, row.QueueID, row.RequestID, row.MediaID, row.ItemID, row.ExternalID, row.EpisodeID, row.State, row.Reason, time.Now().Unix())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// A conditional transition also elects a single sender for a review report.
func (s *Store) SetImportState(ctx context.Context, row ImportCase, state, reason string, command int64) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE eris_import_cases SET state=?,reason=?,command_id=?,updated_at=?
 WHERE scope=? AND transfer=? AND state=?`, state, reason, command, time.Now().Unix(), row.Scope, row.Transfer, row.State)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) ImportIssueReceipt(ctx context.Context, row ImportCase, id int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE eris_import_cases SET issue_id=? WHERE scope=? AND transfer=? AND issue_id=0`, id, row.Scope, row.Transfer)
	return err
}

// The worker only needs live cases. Completed transfer keys remain reserved.
func (s *Store) ActiveImportCases(ctx context.Context, scope string) ([]ImportCase, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT scope,transfer,service,state,reason,queue_id,request_id,media_id,item_id,external_id,episode_id,command_id,issue_id,updated_at
 FROM eris_import_cases WHERE scope=? AND state IN ('review','sending','queued') ORDER BY updated_at,queue_id`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ImportCase
	for rows.Next() {
		var c ImportCase
		if err := rows.Scan(&c.Scope, &c.Transfer, &c.Service, &c.State, &c.Reason, &c.QueueID, &c.RequestID, &c.MediaID, &c.ItemID, &c.ExternalID, &c.EpisodeID, &c.CommandID, &c.IssueID, &c.Updated); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ImportKnown(ctx context.Context, scope, transfer string) (bool, error) {
	var seen bool
	err := s.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM eris_import_cases WHERE scope=? AND transfer=?)`, scope, transfer).Scan(&seen)
	return seen, err
}

func (s *Store) RequestImportState(ctx context.Context, scope string, id int64) (string, error) {
	var state string
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE((SELECT state FROM eris_import_cases WHERE scope=? AND request_id=? AND state IN ('review','queued') ORDER BY state='review' DESC LIMIT 1),'')`, scope, id).Scan(&state)
	return state, err
}
