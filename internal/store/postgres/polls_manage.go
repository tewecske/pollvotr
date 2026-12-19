package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/tewecske/pollvotr/internal/service"
)

var (
	_ service.AdminPollRepository = (*PollRepository)(nil)
)

// positionShift moves every option out of the way of the unique
// (poll_id, position) index while an edit renumbers them.
const positionShift = 1_000_000

// UpdatePollContent writes the poll's text and selection mode and applies the
// option changes in one transaction.
func (r *PollRepository) UpdatePollContent(ctx context.Context, poll service.Poll, expectedVersion int64, change service.OptionChange) (service.Poll, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.Poll{}, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return service.Poll{}, wrapOperation("begin edit poll", err)
	}
	defer func() { _ = tx.Rollback() }()

	var maxChoices sql.NullInt32
	if poll.MaxChoices > 0 {
		maxChoices = sql.NullInt32{Int32: int32(poll.MaxChoices), Valid: true}
	}
	updated, err := scanPoll(tx.QueryRowContext(ctx, `
		UPDATE polls p
		SET title = $3, description = $4, multi_select = $5, max_choices = $6,
			last_activity_at = $7, updated_at = $8, version = version + 1
		WHERE p.id = $1 AND p.version = $2
		RETURNING `+pollColumns,
		poll.ID, expectedVersion, poll.Title, poll.Description, poll.MultiSelect, maxChoices,
		poll.LastActivityAt, poll.UpdatedAt))
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM polls WHERE id = $1)`, poll.ID).Scan(&exists); err != nil {
			return service.Poll{}, wrapOperation("classify poll edit", err)
		}
		return service.Poll{}, service.ClassifyStaleWrite(!exists)
	}
	if err != nil {
		return service.Poll{}, wrapOperation("update poll content", err)
	}

	for _, id := range change.Remove {
		if _, err := tx.ExecContext(ctx, `DELETE FROM poll_options WHERE id = $1 AND poll_id = $2`, id, poll.ID); err != nil {
			return service.Poll{}, wrapOperation("delete poll option", err)
		}
	}
	// A vote whose every answer went with a removed option is gone too, so the
	// voter can vote again and the voter count stays true.
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM votes v
		WHERE v.poll_id = $1 AND NOT EXISTS (SELECT 1 FROM vote_answers a WHERE a.vote_id = v.id)
	`, poll.ID); err != nil {
		return service.Poll{}, wrapOperation("delete empty votes", err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE poll_options SET position = position + $2 WHERE poll_id = $1`, poll.ID, positionShift); err != nil {
		return service.Poll{}, wrapOperation("shift option positions", err)
	}
	for _, option := range change.Update {
		result, err := tx.ExecContext(ctx, `
			UPDATE poll_options
			SET position = $3, label = NULLIF($4, ''), slot_date = NULLIF($5, '')::date,
				starts_at = NULLIF($6, '')::time, ends_at = NULLIF($7, '')::time
			WHERE id = $1 AND poll_id = $2
		`, option.ID, poll.ID, option.Position, option.Label, option.SlotDate, option.StartsAt, option.EndsAt)
		if err != nil {
			return service.Poll{}, wrapOperation("update poll option", err)
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return service.Poll{}, service.ErrInvalidPollOptions
		}
	}
	for _, option := range change.Add {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO poll_options (poll_id, position, label, slot_date, starts_at, ends_at)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, '')::date, NULLIF($5, '')::time, NULLIF($6, '')::time)
		`, poll.ID, option.Position, option.Label, option.SlotDate, option.StartsAt, option.EndsAt); err != nil {
			return service.Poll{}, wrapOperation("insert poll option", err)
		}
	}
	if change.RequireSingle {
		var several bool
		if err := tx.QueryRowContext(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM vote_answers a JOIN votes v ON v.id = a.vote_id
				WHERE v.poll_id = $1 GROUP BY a.vote_id HAVING count(*) > 1
			)
		`, poll.ID).Scan(&several); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return service.Poll{}, wrapOperation("check single votes", err)
		}
		if several {
			return service.Poll{}, service.ErrMultiVoteExists
		}
	}
	if err := tx.Commit(); err != nil {
		return service.Poll{}, wrapOperation("commit edit poll", err)
	}
	return updated, nil
}

// DeletePoll removes a poll; options, votes, and answers cascade.
func (r *PollRepository) DeletePoll(ctx context.Context, pollID int64) error {
	db, err := r.database(ctx)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(ctx, `DELETE FROM polls WHERE id = $1`, pollID)
	if err != nil {
		return wrapOperation("delete poll", err)
	}
	if count, _ := result.RowsAffected(); count == 0 {
		return service.ErrPollNotFound
	}
	return nil
}

// CountVotes returns the number of votes of a poll.
func (r *PollRepository) CountVotes(ctx context.Context, pollID int64) (int, error) {
	db, err := r.database(ctx)
	if err != nil {
		return 0, err
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM votes WHERE poll_id = $1`, pollID).Scan(&count); err != nil {
		return 0, wrapOperation("count votes", err)
	}
	return count, nil
}

// ListAdminPolls lists every poll, newest first, with its creator and votes.
func (r *PollRepository) ListAdminPolls(ctx context.Context, limit, offset int) ([]service.AdminPollRow, int, error) {
	db, err := r.database(ctx)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM polls`).Scan(&total); err != nil {
		return nil, 0, wrapOperation("count polls", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT `+pollColumns+`, (SELECT count(*) FROM votes v WHERE v.poll_id = p.id),
			COALESCE(u.email, ''), COALESCE(u.display_name, u.username, ''), u.is_guest
		FROM polls p JOIN users u ON u.id = p.creator_id
		ORDER BY p.created_at DESC, p.id DESC LIMIT $1 OFFSET $2
	`, limit, offset)
	if err != nil {
		return nil, 0, wrapOperation("list admin polls", err)
	}
	defer func() { _ = rows.Close() }()
	var list []service.AdminPollRow
	for rows.Next() {
		var row service.AdminPollRow
		poll, err := scanPoll(rows, &row.VoteCount, &row.CreatorEmail, &row.CreatorName, &row.CreatorGuest)
		if err != nil {
			return nil, 0, wrapOperation("scan admin poll", err)
		}
		row.Poll = poll
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, wrapOperation("list admin polls", err)
	}
	return list, total, nil
}
