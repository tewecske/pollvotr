package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
	"time"
)

// pollMemory is an in-memory PollRepository for service tests.
type pollMemory struct {
	polls   map[string]Poll
	options map[int64][]PollOption
	votes   map[[2]int64][]int64
	answers map[[2]int64]map[int64]int
	names   map[int64]string
	nextID  int64
}

func newPollMemory() *pollMemory {
	return &pollMemory{
		polls:   map[string]Poll{},
		options: map[int64][]PollOption{},
		votes:   map[[2]int64][]int64{},
		answers: map[[2]int64]map[int64]int{},
		names:   map[int64]string{},
		nextID:  1,
	}
}

func (m *pollMemory) CreatePoll(_ context.Context, poll Poll, options []PollOption) (Poll, []PollOption, error) {
	if _, taken := m.polls[poll.Slug]; taken {
		return Poll{}, nil, ErrPollSlugTaken
	}
	poll.ID = m.nextID
	m.nextID++
	created := make([]PollOption, len(options))
	for i, option := range options {
		option.ID = m.nextID
		option.PollID = poll.ID
		m.nextID++
		created[i] = option
	}
	m.polls[poll.Slug] = poll
	m.options[poll.ID] = created
	return poll, created, nil
}

func (m *pollMemory) FindPollBySlug(_ context.Context, slug string) (Poll, []PollOption, error) {
	poll, ok := m.polls[slug]
	if !ok {
		return Poll{}, nil, ErrPollNotFound
	}
	return poll, m.options[poll.ID], nil
}

func (m *pollMemory) FindVote(_ context.Context, pollID, userID int64) ([]int64, bool, error) {
	ids, ok := m.votes[[2]int64{pollID, userID}]
	return ids, ok, nil
}

func (m *pollMemory) SaveVote(_ context.Context, pollID, userID int64, optionIDs []int64, _ int64, allowChange bool) error {
	key := [2]int64{pollID, userID}
	if _, ok := m.votes[key]; ok && !allowChange {
		return ErrVoteChangeNotAllowed
	}
	m.votes[key] = optionIDs
	return nil
}

func (m *pollMemory) Tally(_ context.Context, pollID int64, withNames bool) (PollTally, error) {
	tally := PollTally{Options: map[int64]OptionTally{}}
	for key, ids := range m.votes {
		if key[0] != pollID {
			continue
		}
		tally.Voters++
		for _, id := range ids {
			option := tally.Options[id]
			option.Count++
			if withNames {
				option.Voters = append(option.Voters, m.names[key[1]])
			}
			tally.Options[id] = option
		}
	}
	return tally, nil
}

func (m *pollMemory) FindAnswers(_ context.Context, pollID, userID int64) (map[int64]int, bool, error) {
	answers, ok := m.answers[[2]int64{pollID, userID}]
	return answers, ok, nil
}

func (m *pollMemory) SaveAnswers(_ context.Context, pollID, userID int64, answers map[int64]int, _ int64, allowChange bool) error {
	key := [2]int64{pollID, userID}
	if _, ok := m.answers[key]; ok && !allowChange {
		return ErrVoteChangeNotAllowed
	}
	m.answers[key] = answers
	m.votes[key] = nil
	for id := range answers {
		m.votes[key] = append(m.votes[key], id)
	}
	return nil
}

func (m *pollMemory) TallyAnswers(_ context.Context, pollID int64, withNames bool) (DateTally, error) {
	tally := DateTally{Options: map[int64]SlotTally{}}
	keys := make([][2]int64, 0, len(m.answers))
	for key := range m.answers {
		if key[0] == pollID {
			keys = append(keys, key)
		}
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i][1] < keys[j][1] })
	for _, key := range keys {
		tally.Voters++
		ballot := DateBallot{Name: m.names[key[1]], Answers: m.answers[key]}
		for id, answer := range m.answers[key] {
			counted := tally.Options[id]
			switch answer {
			case AnswerYes:
				counted.Yes++
			case AnswerMaybe:
				counted.Maybe++
			default:
				counted.No++
			}
			tally.Options[id] = counted
		}
		if withNames {
			tally.Ballots = append(tally.Ballots, ballot)
		}
	}
	return tally, nil
}

func (m *pollMemory) ListCreatedPolls(_ context.Context, userID int64) ([]PollSummary, error) {
	var out []PollSummary
	for _, poll := range m.polls {
		if poll.CreatorID == userID {
			out = append(out, PollSummary{Poll: poll})
		}
	}
	return out, nil
}

func (m *pollMemory) ListVotedPolls(_ context.Context, userID int64) ([]PollSummary, error) {
	var out []PollSummary
	for _, poll := range m.polls {
		if _, ok := m.votes[[2]int64{poll.ID, userID}]; ok {
			out = append(out, PollSummary{Poll: poll})
		}
	}
	return out, nil
}

type pollUsersStub struct {
	UserRepository
	updated []User
}

func (s *pollUsersStub) UpdateUser(_ context.Context, user User, _ int64) (User, error) {
	s.updated = append(s.updated, user)
	return user, nil
}

func validPollInput() PollInput {
	return PollInput{Settings: DefaultPollSettings(), Title: " Lunch? ", Description: "Pick", Options: []string{"Pizza", " Sushi ", "", "Soup"}}
}

func TestPollServiceCreate(t *testing.T) {
	repo := newPollMemory()
	polls, err := NewPollService(repo)
	if err != nil {
		t.Fatal(err)
	}
	poll, err := polls.Create(context.Background(), 7, validPollInput())
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if poll.Title != "Lunch?" || poll.CreatorID != 7 || poll.Kind != PollKindChoice || poll.Results != PollResultsAfterVote || !poll.VoteChange {
		t.Fatalf("poll = %+v", poll)
	}
	if _, ok := NormalizePollSlug(poll.Slug); !ok || len(poll.Slug) != 16 {
		t.Fatalf("slug %q is not a 16 character Crockford slug", poll.Slug)
	}
	if got := repo.options[poll.ID]; len(got) != 3 || got[1].Label != "Sushi" || got[2].Position != 2 {
		t.Fatalf("options = %+v, want three trimmed in order", got)
	}
}

func TestPollServiceCreateValidation(t *testing.T) {
	many := make([]string, 31)
	for i := range many {
		many[i] = strings.Repeat("x", i+1)
	}
	tests := []struct {
		name   string
		mutate func(*PollInput)
		want   error
	}{
		{"empty title", func(i *PollInput) { i.Title = "  " }, ErrInvalidPollTitle},
		{"long title", func(i *PollInput) { i.Title = strings.Repeat("a", 201) }, ErrInvalidPollTitle},
		{"long description", func(i *PollInput) { i.Description = strings.Repeat("a", 2001) }, ErrInvalidPollDescription},
		{"one option", func(i *PollInput) { i.Options = []string{"only", " "} }, ErrInvalidPollOptions},
		{"thirty one options", func(i *PollInput) { i.Options = many }, ErrInvalidPollOptions},
		{"duplicate option", func(i *PollInput) { i.Options = []string{"A", "a"} }, ErrInvalidPollOptions},
		{"long option", func(i *PollInput) { i.Options = []string{"A", strings.Repeat("b", 201)} }, ErrInvalidPollOptions},
		{"maximum on single select", func(i *PollInput) { i.MaxChoices = 2 }, ErrInvalidPollMaxChoices},
		{"maximum of one", func(i *PollInput) { i.MultiSelect, i.MaxChoices = true, 1 }, ErrInvalidPollMaxChoices},
		{"maximum above options", func(i *PollInput) { i.MultiSelect, i.MaxChoices = true, 4 }, ErrInvalidPollMaxChoices},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			polls, _ := NewPollService(newPollMemory())
			input := validPollInput()
			test.mutate(&input)
			if _, err := polls.Create(context.Background(), 1, input); !errors.Is(err, test.want) {
				t.Fatalf("Create() error = %v, want %v", err, test.want)
			}
		})
	}
	polls, _ := NewPollService(newPollMemory())
	if _, err := polls.Create(context.Background(), 0, validPollInput()); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("Create() without creator error = %v", err)
	}
	input := validPollInput()
	input.MultiSelect, input.MaxChoices = true, 3
	if poll, err := polls.Create(context.Background(), 1, input); err != nil || poll.MaxChoices != 3 || !poll.MultiSelect {
		t.Fatalf("multi select poll = %+v, %v", poll, err)
	}
}

func TestPollServiceRetriesSlugCollisions(t *testing.T) {
	repo := &collidingRepo{pollMemory: newPollMemory(), collisions: 2}
	polls, _ := NewPollService(repo)
	if _, err := polls.Create(context.Background(), 1, validPollInput()); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	repo.collisions = 99
	if _, err := polls.Create(context.Background(), 1, validPollInput()); !errors.Is(err, ErrPollSlugTaken) {
		t.Fatalf("Create() error = %v, want ErrPollSlugTaken", err)
	}
}

type collidingRepo struct {
	*pollMemory
	collisions int
}

func (r *collidingRepo) CreatePoll(ctx context.Context, poll Poll, options []PollOption) (Poll, []PollOption, error) {
	if r.collisions > 0 {
		r.collisions--
		return Poll{}, nil, ErrPollSlugTaken
	}
	return r.pollMemory.CreatePoll(ctx, poll, options)
}

func TestNormalizePollSlug(t *testing.T) {
	good, ok := NormalizePollSlug("7xk2m9qrt4vw8b3n")
	if !ok || good != "7XK2M9QRT4VW8B3N" {
		t.Fatalf("NormalizePollSlug(lower) = %q, %v", good, ok)
	}
	if got, ok := NormalizePollSlug("OIL0000000000000"); !ok || got != "0110000000000000" {
		t.Fatalf("NormalizePollSlug(OIL) = %q, %v", got, ok)
	}
	for _, bad := range []string{"", "short", "7XK2M9QRT4VW8B3NN", "7XK2M9QRT4VW8B3U", "7XK2M9QRT4VW8B3!"} {
		if _, ok := NormalizePollSlug(bad); ok {
			t.Errorf("NormalizePollSlug(%q) accepted", bad)
		}
	}
}

func TestPollServiceMine(t *testing.T) {
	repo := newPollMemory()
	polls, _ := NewPollService(repo)
	created, _ := polls.Create(context.Background(), 1, validPollInput())
	repo.votes[[2]int64{created.ID, 2}] = []int64{repo.options[created.ID][0].ID}
	mine, err := polls.Mine(context.Background(), 1)
	if err != nil || len(mine.Created) != 1 || len(mine.Voted) != 0 || !mine.Created[0].IsCreator {
		t.Fatalf("creator Mine() = %+v, %v", mine, err)
	}
	mine, err = polls.Mine(context.Background(), 2)
	if err != nil || len(mine.Created) != 0 || len(mine.Voted) != 1 || !mine.Voted[0].HasVoted {
		t.Fatalf("voter Mine() = %+v, %v", mine, err)
	}
	if _, err := polls.Mine(context.Background(), 0); !errors.Is(err, ErrInvalidUserID) {
		t.Fatalf("Mine(0) error = %v", err)
	}
}

func newVoteFixture(t *testing.T, mutate func(*PollInput)) (*VoteService, *pollMemory, *pollUsersStub, Poll, []PollOption) {
	t.Helper()
	repo := newPollMemory()
	polls, _ := NewPollService(repo)
	input := validPollInput()
	if mutate != nil {
		mutate(&input)
	}
	poll, err := polls.Create(context.Background(), 1, input)
	if err != nil {
		t.Fatal(err)
	}
	users := &pollUsersStub{}
	votes, err := NewVoteService(repo, users)
	if err != nil {
		t.Fatal(err)
	}
	return votes, repo, users, poll, repo.options[poll.ID]
}

func named(id int64, name string) User { return User{ID: id, DisplayName: &name} }

func TestVoteSingleSelectAndResults(t *testing.T) {
	votes, repo, _, poll, options := newVoteFixture(t, nil)
	ctx := context.Background()
	voter := named(2, "Ann")
	repo.names[2], repo.names[3] = "Ann", "Bob"

	view, err := votes.View(ctx, poll.Slug, voter)
	if err != nil || view.ShowResults || !view.CanVote || view.NeedsName {
		t.Fatalf("before vote view = %+v, %v; want results hidden", view, err)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatalf("Cast() error = %v", err)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(3, "Bob"), OptionIDs: []int64{options[0].ID}}); err != nil {
		t.Fatal(err)
	}
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: named(4, "Cy"), OptionIDs: []int64{options[1].ID}}); err != nil {
		t.Fatal(err)
	}
	view, err = votes.View(ctx, strings.ToLower(poll.Slug), voter)
	if err != nil || !view.ShowResults || !view.HasVoted || view.Voters != 3 {
		t.Fatalf("after vote view = %+v, %v", view, err)
	}
	if first := view.Results[0]; first.Count != 2 || first.Percent != 67 || len(first.Voters) != 2 || !first.Chosen {
		t.Fatalf("first result = %+v, want 2 votes 67%% with names", first)
	}
	if view.Results[2].Count != 0 || view.Results[2].Percent != 0 {
		t.Fatalf("third result = %+v, want empty", view.Results[2])
	}
	// The creator sees results without voting; a stranger who has not voted does not.
	if view, _ := votes.View(ctx, poll.Slug, User{ID: 1}); !view.ShowResults || !view.IsCreator {
		t.Fatalf("creator view = %+v, want results", view)
	}
	if view, _ := votes.View(ctx, poll.Slug, User{}); view.ShowResults || !view.NeedsName {
		t.Fatalf("visitor view = %+v, want hidden results and a name field", view)
	}
}

func TestVoteChangeReplacesChoice(t *testing.T) {
	votes, repo, _, poll, options := newVoteFixture(t, nil)
	ctx := context.Background()
	voter := named(2, "Ann")
	for _, option := range []PollOption{options[0], options[1]} {
		if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{option.ID}}); err != nil {
			t.Fatalf("Cast() error = %v", err)
		}
	}
	if got := repo.votes[[2]int64{poll.ID, 2}]; len(got) != 1 || got[0] != options[1].ID {
		t.Fatalf("stored vote = %v, want the second option only", got)
	}
	stored := repo.polls[poll.Slug]
	stored.VoteChange = false
	repo.polls[poll.Slug] = stored
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID}}); !errors.Is(err, ErrVoteChangeNotAllowed) {
		t.Fatalf("Cast() error = %v, want ErrVoteChangeNotAllowed", err)
	}
	if view, _ := votes.View(ctx, poll.Slug, voter); view.CanVote {
		t.Fatalf("view.CanVote = true on a poll without vote changes")
	}
}

func TestVoteValidation(t *testing.T) {
	ctx := context.Background()
	votes, _, _, poll, options := newVoteFixture(t, nil)
	voter := named(2, "Ann")
	tests := []struct {
		name string
		ids  []int64
		want error
	}{
		{"none", nil, ErrInvalidBallot},
		{"two on single select", []int64{options[0].ID, options[1].ID}, ErrInvalidBallot},
		{"unknown option", []int64{9999}, ErrInvalidBallot},
	}
	for _, test := range tests {
		if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: test.ids}); !errors.Is(err, test.want) {
			t.Errorf("%s: Cast() error = %v, want %v", test.name, err, test.want)
		}
	}
	if err := votes.Check(ctx, VoteInput{Slug: "NOTASLUG", User: voter}); !errors.Is(err, ErrPollNotFound) {
		t.Errorf("Check(unknown) error = %v", err)
	}
	// The same option twice counts once.
	if err := votes.Check(ctx, VoteInput{Slug: poll.Slug, User: voter, OptionIDs: []int64{options[0].ID, options[0].ID}}); err != nil {
		t.Errorf("duplicate option ID error = %v, want it collapsed", err)
	}

	multi, _, _, mpoll, moptions := newVoteFixture(t, func(i *PollInput) { i.MultiSelect, i.MaxChoices = true, 2 })
	if err := multi.Check(ctx, VoteInput{Slug: mpoll.Slug, User: voter, OptionIDs: []int64{moptions[0].ID, moptions[1].ID}}); err != nil {
		t.Errorf("two of max two error = %v", err)
	}
	if err := multi.Check(ctx, VoteInput{Slug: mpoll.Slug, User: voter, OptionIDs: []int64{moptions[0].ID, moptions[1].ID, moptions[2].ID}}); !errors.Is(err, ErrTooManyChoices) {
		t.Errorf("three of max two error = %v, want ErrTooManyChoices", err)
	}
}

func TestVoteClosedPoll(t *testing.T) {
	votes, repo, _, poll, options := newVoteFixture(t, nil)
	past := time.Now().Add(-time.Hour).Unix()
	stored := repo.polls[poll.Slug]
	stored.ClosedAt = &past
	repo.polls[poll.Slug] = stored
	if err := votes.Cast(context.Background(), VoteInput{Slug: poll.Slug, User: named(2, "Ann"), OptionIDs: []int64{options[0].ID}}); !errors.Is(err, ErrPollClosed) {
		t.Fatalf("Cast() error = %v, want ErrPollClosed", err)
	}
}

func TestVoteDisplayName(t *testing.T) {
	ctx := context.Background()
	votes, repo, users, poll, options := newVoteFixture(t, nil)
	guest := User{ID: 5, IsGuest: true}
	input := VoteInput{Slug: poll.Slug, User: guest, OptionIDs: []int64{options[0].ID}}
	if err := votes.Cast(ctx, input); !errors.Is(err, ErrDisplayNameRequired) {
		t.Fatalf("Cast() without name error = %v, want ErrDisplayNameRequired", err)
	}
	input.DisplayName = "  Zoe  "
	if err := votes.Cast(ctx, input); err != nil {
		t.Fatalf("Cast() error = %v", err)
	}
	if len(users.updated) != 1 || users.updated[0].DisplayName == nil || *users.updated[0].DisplayName != "Zoe" {
		t.Fatalf("updated users = %+v, want the trimmed display name stored", users.updated)
	}

	// An anonymous poll never asks for a name.
	stored := repo.polls[poll.Slug]
	stored.Anonymous = true
	repo.polls[poll.Slug] = stored
	if err := votes.Cast(ctx, VoteInput{Slug: poll.Slug, User: User{ID: 6, IsGuest: true}, OptionIDs: []int64{options[1].ID}}); err != nil {
		t.Fatalf("anonymous poll Cast() error = %v", err)
	}
	if len(users.updated) != 1 {
		t.Fatalf("anonymous poll stored a name: %+v", users.updated)
	}
}

func TestResultsVisibilityRules(t *testing.T) {
	ctx := context.Background()
	votes, repo, _, poll, _ := newVoteFixture(t, nil)
	set := func(mode string, closed bool) {
		stored := repo.polls[poll.Slug]
		stored.Results = mode
		stored.ClosedAt = nil
		if closed {
			past := time.Now().Add(-time.Minute).Unix()
			stored.ClosedAt = &past
		}
		repo.polls[poll.Slug] = stored
	}
	visitor := User{ID: 9}
	set(PollResultsAlways, false)
	if view, _ := votes.View(ctx, poll.Slug, visitor); !view.ShowResults {
		t.Error("always: results hidden from a non-voter")
	}
	set(PollResultsAfterClose, false)
	if view, _ := votes.View(ctx, poll.Slug, visitor); view.ShowResults {
		t.Error("after_close: results shown while open")
	}
	set(PollResultsAfterClose, true)
	if view, _ := votes.View(ctx, poll.Slug, visitor); !view.ShowResults {
		t.Error("after_close: results hidden after closing")
	}
}
