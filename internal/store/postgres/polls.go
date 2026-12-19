package postgres

import (
	"context"
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/tewecske/pollvotr/internal/service"
)

// PollRepository persists polls, options, and votes in PostgreSQL.
type PollRepository struct {
	adapter *Adapter
}

// NewPollRepository constructs a PostgreSQL poll repository over db.
func NewPollRepository(db *sql.DB) (*PollRepository, error) {
	adapter, err := New(db)
	if err != nil {
		return nil, err
	}
	return &PollRepository{adapter: adapter}, nil
}

var _ service.PollRepository = (*PollRepository)(nil)

const pollColumns = `p.id, p.slug, p.creator_id, p.kind, p.title, p.description, p.multi_select,
	p.max_choices, p.results, p.anonymous, p.vote_change, p.signed_in_only, p.deadline, p.closed_at,
	p.last_activity_at, p.retention_warned_at, p.created_at, p.updated_at, p.version, COALESCE(p.time_zone, '')`

func scanPoll(row interface{ Scan(...any) error }, extra ...any) (service.Poll, error) {
	var (
		poll       service.Poll
		maxChoices sql.NullInt32
		deadline   sql.NullInt64
		closedAt   sql.NullInt64
		warned     sql.NullInt64
	)
	dest := append([]any{
		&poll.ID, &poll.Slug, &poll.CreatorID, &poll.Kind, &poll.Title, &poll.Description, &poll.MultiSelect,
		&maxChoices, &poll.Results, &poll.Anonymous, &poll.VoteChange, &poll.SignedInOnly, &deadline, &closedAt,
		&poll.LastActivityAt, &warned, &poll.CreatedAt, &poll.UpdatedAt, &poll.Version, &poll.TimeZone,
	}, extra...)
	if err := row.Scan(dest...); err != nil {
		return service.Poll{}, err
	}
	poll.MaxChoices = int(maxChoices.Int32)
	poll.Deadline = nullableInt64(deadline)
	poll.ClosedAt = nullableInt64(closedAt)
	poll.RetentionWarned = nullableInt64(warned)
	return poll, nil
}

// CreatePoll inserts the poll and its options in one transaction.
func (r *PollRepository) CreatePoll(ctx context.Context, poll service.Poll, options []service.PollOption) (service.Poll, []service.PollOption, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.Poll{}, nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return service.Poll{}, nil, wrapOperation("begin create poll", err)
	}
	defer func() { _ = tx.Rollback() }()

	var maxChoices sql.NullInt32
	if poll.MaxChoices > 0 {
		maxChoices = sql.NullInt32{Int32: int32(poll.MaxChoices), Valid: true}
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO polls (slug, creator_id, kind, title, description, multi_select, max_choices, results,
			anonymous, vote_change, signed_in_only, deadline, closed_at, last_activity_at, created_at, updated_at, time_zone)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, NULLIF($17, ''))
		RETURNING id, version
	`, poll.Slug, poll.CreatorID, poll.Kind, poll.Title, poll.Description, poll.MultiSelect, maxChoices, poll.Results,
		poll.Anonymous, poll.VoteChange, poll.SignedInOnly, poll.Deadline, poll.ClosedAt, poll.LastActivityAt,
		poll.CreatedAt, poll.UpdatedAt, poll.TimeZone).Scan(&poll.ID, &poll.Version)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return service.Poll{}, nil, service.ErrPollSlugTaken
		}
		return service.Poll{}, nil, wrapOperation("insert poll", err)
	}
	created := make([]service.PollOption, len(options))
	for i, option := range options {
		option.PollID = poll.ID
		err := tx.QueryRowContext(ctx, `
			INSERT INTO poll_options (poll_id, position, label, slot_date, starts_at, ends_at)
			VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, '')::date, NULLIF($5, '')::time, NULLIF($6, '')::time)
			RETURNING id
		`, poll.ID, option.Position, option.Label, option.SlotDate, option.StartsAt, option.EndsAt).Scan(&option.ID)
		if err != nil {
			return service.Poll{}, nil, wrapOperation("insert poll option", err)
		}
		created[i] = option
	}
	if err := tx.Commit(); err != nil {
		return service.Poll{}, nil, wrapOperation("commit create poll", err)
	}
	return poll, created, nil
}

// FindPollBySlug returns the poll and its options by position.
func (r *PollRepository) FindPollBySlug(ctx context.Context, slug string) (service.Poll, []service.PollOption, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.Poll{}, nil, err
	}
	poll, err := scanPoll(db.QueryRowContext(ctx, `SELECT `+pollColumns+` FROM polls p WHERE p.slug = $1`, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return service.Poll{}, nil, service.ErrPollNotFound
	}
	if err != nil {
		return service.Poll{}, nil, wrapOperation("find poll", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, poll_id, position, COALESCE(label, ''), COALESCE(to_char(slot_date, 'YYYY-MM-DD'), ''),
			COALESCE(to_char(starts_at, 'HH24:MI'), ''), COALESCE(to_char(ends_at, 'HH24:MI'), '')
		FROM poll_options WHERE poll_id = $1 ORDER BY position
	`, poll.ID)
	if err != nil {
		return service.Poll{}, nil, wrapOperation("list poll options", err)
	}
	defer func() { _ = rows.Close() }()
	var options []service.PollOption
	for rows.Next() {
		var option service.PollOption
		if err := rows.Scan(&option.ID, &option.PollID, &option.Position, &option.Label, &option.SlotDate, &option.StartsAt, &option.EndsAt); err != nil {
			return service.Poll{}, nil, wrapOperation("scan poll option", err)
		}
		options = append(options, option)
	}
	if err := rows.Err(); err != nil {
		return service.Poll{}, nil, wrapOperation("list poll options", err)
	}
	return poll, options, nil
}

// FindVote returns the options one account chose in a poll.
func (r *PollRepository) FindVote(ctx context.Context, pollID, userID int64) ([]int64, bool, error) {
	db, err := r.database(ctx)
	if err != nil {
		return nil, false, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT va.option_id
		FROM votes v
		JOIN vote_answers va ON va.vote_id = v.id
		JOIN poll_options o ON o.id = va.option_id
		WHERE v.poll_id = $1 AND v.user_id = $2
		ORDER BY o.position
	`, pollID, userID)
	if err != nil {
		return nil, false, wrapOperation("find vote", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, false, wrapOperation("scan vote", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, false, wrapOperation("find vote", err)
	}
	return ids, len(ids) > 0, nil
}

// SaveVote inserts or replaces one account's choice poll vote.
func (r *PollRepository) SaveVote(ctx context.Context, pollID, userID int64, optionIDs []int64, now int64, allowChange bool) error {
	answers := make(map[int64]int, len(optionIDs))
	for _, id := range optionIDs {
		answers[id] = service.AnswerYes
	}
	return r.SaveAnswers(ctx, pollID, userID, answers, now, allowChange)
}

// SaveAnswers inserts or replaces one account's vote in a transaction.
func (r *PollRepository) SaveAnswers(ctx context.Context, pollID, userID int64, answers map[int64]int, now int64, allowChange bool) error {
	db, err := r.database(ctx)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return wrapOperation("begin save vote", err)
	}
	defer func() { _ = tx.Rollback() }()

	var voteID int64
	err = tx.QueryRowContext(ctx, `
		INSERT INTO votes (poll_id, user_id, created_at, updated_at) VALUES ($1, $2, $3, $3)
		ON CONFLICT (poll_id, user_id) DO NOTHING
		RETURNING id
	`, pollID, userID, now).Scan(&voteID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if !allowChange {
			return service.ErrVoteChangeNotAllowed
		}
		if err := tx.QueryRowContext(ctx, `
			UPDATE votes SET updated_at = $3, version = version + 1
			WHERE poll_id = $1 AND user_id = $2 RETURNING id
		`, pollID, userID, now).Scan(&voteID); err != nil {
			return wrapOperation("update vote", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM vote_answers WHERE vote_id = $1`, voteID); err != nil {
			return wrapOperation("clear vote answers", err)
		}
	case err != nil:
		if errors.Is(ClassifyError(err), ErrInvalidData) {
			return service.ErrPollNotFound
		}
		return wrapOperation("insert vote", err)
	}
	for optionID, answer := range answers {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO vote_answers (vote_id, option_id, answer) VALUES ($1, $2, $3)
		`, voteID, optionID, answer); err != nil {
			if errors.Is(ClassifyError(err), ErrInvalidData) {
				return service.ErrInvalidBallot
			}
			return wrapOperation("insert vote answer", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE polls SET last_activity_at = $2 WHERE id = $1`, pollID, now); err != nil {
		return wrapOperation("touch poll", err)
	}
	if err := tx.Commit(); err != nil {
		return wrapOperation("commit vote", err)
	}
	return nil
}

// Tally counts votes per option.
func (r *PollRepository) Tally(ctx context.Context, pollID int64, withNames bool) (service.PollTally, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.PollTally{}, err
	}
	tally := service.PollTally{Options: map[int64]service.OptionTally{}}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM votes WHERE poll_id = $1`, pollID).Scan(&tally.Voters); err != nil {
		return service.PollTally{}, wrapOperation("count voters", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT va.option_id, COALESCE(u.display_name, '')
		FROM vote_answers va
		JOIN votes v ON v.id = va.vote_id
		JOIN users u ON u.id = v.user_id
		WHERE v.poll_id = $1
		ORDER BY v.created_at, v.id
	`, pollID)
	if err != nil {
		return service.PollTally{}, wrapOperation("tally votes", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			optionID int64
			name     string
		)
		if err := rows.Scan(&optionID, &name); err != nil {
			return service.PollTally{}, wrapOperation("scan tally", err)
		}
		option := tally.Options[optionID]
		option.Count++
		if withNames {
			option.Voters = append(option.Voters, name)
		}
		tally.Options[optionID] = option
	}
	if err := rows.Err(); err != nil {
		return service.PollTally{}, wrapOperation("tally votes", err)
	}
	return tally, nil
}

// UpdatePollSettings writes the creator options, closing state, activity, and
// retention warning when expectedVersion is current.
func (r *PollRepository) UpdatePollSettings(ctx context.Context, poll service.Poll, expectedVersion int64) (service.Poll, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.Poll{}, err
	}
	updated, err := scanPoll(db.QueryRowContext(ctx, `
		UPDATE polls p
		SET results = $3, anonymous = $4, vote_change = $5, signed_in_only = $6, deadline = $7, closed_at = $8,
			retention_warned_at = $9, last_activity_at = $10, updated_at = $11, version = version + 1
		WHERE p.id = $1 AND p.version = $2
		RETURNING `+pollColumns,
		poll.ID, expectedVersion, poll.Results, poll.Anonymous, poll.VoteChange, poll.SignedInOnly, poll.Deadline,
		poll.ClosedAt, poll.RetentionWarned, poll.LastActivityAt, poll.UpdatedAt))
	if errors.Is(err, sql.ErrNoRows) {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM polls WHERE id = $1)`, poll.ID).Scan(&exists); err != nil {
			return service.Poll{}, wrapOperation("classify poll update", err)
		}
		return service.Poll{}, service.ClassifyStaleWrite(!exists)
	}
	if err != nil {
		return service.Poll{}, wrapOperation("update poll settings", err)
	}
	return updated, nil
}

// FindAnswers returns one account's date poll answers by option ID.
func (r *PollRepository) FindAnswers(ctx context.Context, pollID, userID int64) (map[int64]int, bool, error) {
	db, err := r.database(ctx)
	if err != nil {
		return nil, false, err
	}
	rows, err := db.QueryContext(ctx, `
		SELECT va.option_id, va.answer
		FROM votes v JOIN vote_answers va ON va.vote_id = v.id
		WHERE v.poll_id = $1 AND v.user_id = $2
	`, pollID, userID)
	if err != nil {
		return nil, false, wrapOperation("find answers", err)
	}
	defer func() { _ = rows.Close() }()
	answers := map[int64]int{}
	for rows.Next() {
		var optionID int64
		var answer int
		if err := rows.Scan(&optionID, &answer); err != nil {
			return nil, false, wrapOperation("scan answers", err)
		}
		answers[optionID] = answer
	}
	if err := rows.Err(); err != nil {
		return nil, false, wrapOperation("find answers", err)
	}
	return answers, len(answers) > 0, nil
}

// TallyAnswers counts yes, maybe, and no per slot.
func (r *PollRepository) TallyAnswers(ctx context.Context, pollID int64, withNames bool) (service.DateTally, error) {
	db, err := r.database(ctx)
	if err != nil {
		return service.DateTally{}, err
	}
	tally := service.DateTally{Options: map[int64]service.SlotTally{}}
	rows, err := db.QueryContext(ctx, `
		SELECT v.id, va.option_id, va.answer, COALESCE(u.display_name, '')
		FROM vote_answers va
		JOIN votes v ON v.id = va.vote_id
		JOIN users u ON u.id = v.user_id
		WHERE v.poll_id = $1
		ORDER BY v.created_at, v.id
	`, pollID)
	if err != nil {
		return service.DateTally{}, wrapOperation("tally answers", err)
	}
	defer func() { _ = rows.Close() }()
	ballots := map[int64]int{} // vote ID to index in tally.Ballots
	for rows.Next() {
		var (
			voteID, optionID int64
			answer           int
			name             string
		)
		if err := rows.Scan(&voteID, &optionID, &answer, &name); err != nil {
			return service.DateTally{}, wrapOperation("scan answer tally", err)
		}
		index, seen := ballots[voteID]
		if !seen {
			index = len(ballots)
			ballots[voteID] = index
			if withNames {
				tally.Ballots = append(tally.Ballots, service.DateBallot{Name: name, Answers: map[int64]int{}})
			}
		}
		counted := tally.Options[optionID]
		switch answer {
		case service.AnswerYes:
			counted.Yes++
		case service.AnswerMaybe:
			counted.Maybe++
		default:
			counted.No++
		}
		tally.Options[optionID] = counted
		if withNames {
			tally.Ballots[index].Answers[optionID] = answer
		}
	}
	if err := rows.Err(); err != nil {
		return service.DateTally{}, wrapOperation("tally answers", err)
	}
	tally.Voters = len(ballots)
	return tally, nil
}

// ListCreatedPolls lists polls an account created, newest first.
func (r *PollRepository) ListCreatedPolls(ctx context.Context, userID int64) ([]service.PollSummary, error) {
	return r.listPolls(ctx, `
		SELECT `+pollColumns+`, (SELECT count(*) FROM votes v WHERE v.poll_id = p.id), 0
		FROM polls p WHERE p.creator_id = $1 ORDER BY p.created_at DESC, p.id DESC
	`, userID)
}

// ListVotedPolls lists polls an account voted in, most recent vote first.
func (r *PollRepository) ListVotedPolls(ctx context.Context, userID int64) ([]service.PollSummary, error) {
	return r.listPolls(ctx, `
		SELECT `+pollColumns+`, (SELECT count(*) FROM votes c WHERE c.poll_id = p.id), mine.updated_at
		FROM votes mine JOIN polls p ON p.id = mine.poll_id
		WHERE mine.user_id = $1 ORDER BY mine.updated_at DESC, mine.id DESC
	`, userID)
}

func (r *PollRepository) listPolls(ctx context.Context, query string, userID int64) ([]service.PollSummary, error) {
	db, err := r.database(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, query, userID)
	if err != nil {
		return nil, wrapOperation("list polls", err)
	}
	defer func() { _ = rows.Close() }()
	var summaries []service.PollSummary
	for rows.Next() {
		var summary service.PollSummary
		poll, err := scanPoll(rows, &summary.VoteCount, &summary.VotedAt)
		if err != nil {
			return nil, wrapOperation("scan poll", err)
		}
		summary.Poll = poll
		summaries = append(summaries, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapOperation("list polls", err)
	}
	return summaries, nil
}

func (r *PollRepository) database(ctx context.Context) (*sql.DB, error) {
	if err := ValidateContext(ctx); err != nil {
		return nil, err
	}
	if r == nil || r.adapter == nil {
		return nil, ErrNilDatabase
	}
	return r.adapter.DB()
}
