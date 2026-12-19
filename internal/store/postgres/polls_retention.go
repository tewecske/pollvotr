package postgres

import (
	"context"
	"database/sql"

	"github.com/tewecske/pollvotr/internal/service"
)

var _ service.PollRetentionRepository = (*PollRepository)(nil)

// effectiveClose is the moment a poll stopped accepting votes: the earlier of
// its manual close and its deadline. It is NULL for a poll that never closes.
const effectiveClose = `LEAST(p.closed_at, p.deadline)`

// CloseIdlePolls closes open polls without a deadline whose last vote or edit
// is older than idleBefore, closing them at now. It returns the count.
func (r *PollRepository) CloseIdlePolls(ctx context.Context, idleBefore, now int64) (int, error) {
	db, err := r.database(ctx)
	if err != nil {
		return 0, err
	}
	result, err := db.ExecContext(ctx, `
		UPDATE polls
		SET closed_at = $2, updated_at = $2, version = version + 1
		WHERE closed_at IS NULL AND deadline IS NULL AND last_activity_at < $1
	`, idleBefore, now)
	if err != nil {
		return 0, wrapOperation("close idle polls", err)
	}
	return rowsAffected(result), nil
}

// ListPollsToWarn returns closed polls whose closing is at or before
// closedBefore, that have no recorded warning, and whose creator has an email.
func (r *PollRepository) ListPollsToWarn(ctx context.Context, closedBefore int64) ([]service.RetentionPoll, error) {
	db, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT p.id, p.slug, p.title, `+effectiveClose+`, u.email, u.locale
		FROM polls p JOIN users u ON u.id = p.creator_id
		WHERE `+effectiveClose+` <= $1 AND p.retention_warned_at IS NULL
			AND u.email IS NOT NULL AND u.email <> ''
		ORDER BY p.id
	`, closedBefore)
	if err != nil {
		return nil, wrapOperation("list polls to warn", err)
	}
	defer func() { _ = rows.Close() }()
	var polls []service.RetentionPoll
	for rows.Next() {
		var poll service.RetentionPoll
		if err := rows.Scan(&poll.ID, &poll.Slug, &poll.Title, &poll.ClosedAt, &poll.Email, &poll.Locale); err != nil {
			return nil, wrapOperation("scan poll to warn", err)
		}
		polls = append(polls, poll)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapOperation("list polls to warn", err)
	}
	return polls, nil
}

// MarkPollWarned records the warning unless the poll was reopened meanwhile.
// It reports whether a row changed.
func (r *PollRepository) MarkPollWarned(ctx context.Context, pollID, warnedAt, closedBefore int64) (bool, error) {
	db, err := r.database(ctx)
	if err != nil {
		return false, err
	}
	result, err := db.ExecContext(ctx, `
		UPDATE polls p SET retention_warned_at = $2
		WHERE p.id = $1 AND p.retention_warned_at IS NULL AND `+effectiveClose+` <= $3
	`, pollID, warnedAt, closedBefore)
	if err != nil {
		return false, wrapOperation("mark poll warned", err)
	}
	return rowsAffected(result) > 0, nil
}

// DeleteExpiredPolls removes polls closed at or before closedBefore when their
// creator has no email address or their warning was recorded at or before
// warnedBefore. It returns the count.
func (r *PollRepository) DeleteExpiredPolls(ctx context.Context, closedBefore, warnedBefore int64) (int, error) {
	db, err := r.database(ctx)
	if err != nil {
		return 0, err
	}
	result, err := db.ExecContext(ctx, `
		DELETE FROM polls p USING users u
		WHERE u.id = p.creator_id AND `+effectiveClose+` <= $1
			AND (COALESCE(u.email, '') = '' OR (p.retention_warned_at IS NOT NULL AND p.retention_warned_at <= $2))
	`, closedBefore, warnedBefore)
	if err != nil {
		return 0, wrapOperation("delete expired polls", err)
	}
	return rowsAffected(result), nil
}

func rowsAffected(result sql.Result) int {
	count, err := result.RowsAffected()
	if err != nil {
		return 0
	}
	return int(count)
}
