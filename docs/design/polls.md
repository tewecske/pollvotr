# Polls Design

Product decisions and the data model for pollvotr's first version. The
delivery plan is in [../plan.md](../plan.md). Owner answers of 2026-12-19
are included.

## Decisions

### What pollvotr is

Anyone creates a poll, shares its link, and anyone with the link votes. Two
poll types:

- **Choice poll**: a question with text options. The creator picks single
  select (one option) or multiple select, optionally with a maximum number of
  options per vote.
- **Date poll**: proposed dates or date and time slots for an event. Every
  voter answers yes, maybe, or no for each slot.

No comments or notifications in the first version; the only mail is the
retention warning. The template's groups stay but polls do not use them yet
(a later "share with a group" may).

### Who creates and who votes

- Creating a poll needs an account: a signed-in account (single sign-on
  through goweb) or a guest. A visitor without either who clicks "Create a
  poll" becomes a guest first, as the template's guest flow does.
- Voting needs an account too, so one account casts one vote per poll. A
  visitor with neither who opens a poll link sees the poll, and submitting the
  vote form creates the guest account in the same request (rate limited by
  the template's guest rate limit).
- A guest keeps their polls and votes when signing in later
  (`/{language}/guest/upgrade`), because both are keyed by user ID.
- Guests may give a display name. On a poll that shows names, the vote form
  asks for one when the voter has none and stores it as the guest's display
  name. Signed-in accounts show their issuer-owned display name.

### Sharing

- Each poll has a random slug: 16 characters from the Crockford base32
  alphabet (80 bits), for example `/en/p/7XK2M9QRT4VW8B3N`. Unknown slugs
  answer 404. Polls are never listed publicly.
- The poll page shows its link with a copy button.
- The creator manages a poll through their account ("My polls"), not through
  a secret admin link.

### Creator options

Set when creating a poll and changeable later:

| Option | Values | Default |
| --- | --- | --- |
| Results visible | always; after voting; after the poll closes | after voting |
| Voter names | shown; anonymous | shown |
| Deadline | none or a date and time | none |
| Changing a vote | allowed until the poll closes; not allowed | allowed |
| Who can vote | anyone with the link (guests too); signed-in accounts only | anyone with the link |

- **Anonymous** hides voter names from everyone, the creator included.
  Votes still record the account (to allow one vote per account and vote
  changes), so anonymity means "not shown", not "unknowable to the operator".
  The create form says so.
- A poll closes at its deadline or when the creator closes it. The creator can
  reopen a closed poll; reopening a poll whose deadline has passed requires a
  new deadline or none.
- **Signed-in accounts only**: a guest or a visitor without an account sees
  the poll and a "Sign in to vote" button instead of the vote form. A guest
  signs in through the guest upgrade, keeping their data, and returns to the
  poll. Switching an existing poll to signed-in only keeps the guests' votes
  already cast; the results do not mark them.
- Deadlines are entered and shown in UTC (the form says so) until date polls
  bring per-poll time zones. A deadline on create or edit must lie in the
  future; an unchanged passed deadline may stay.
- Creator-only routes: `/p/{slug}/settings` (GET, POST with the poll's
  `version`), `POST /p/{slug}/close`, `POST /p/{slug}/reopen`. Another account
  gets 403, an unknown slug 404. Reopening a poll whose deadline passed needs a
  new deadline or an explicit empty one; it also resets the retention warning.
  Closing is idempotent.
- "Sign in to vote" is `POST /p/{slug}/sign-in`: it remembers the poll in the
  `pollvotr_return` cookie and sends a guest to `/guest/upgrade` (a visitor to
  `/sign-in`); the sign-in callback returns to the poll instead of the home
  page. The vote form and the vote route enforce the option, so a guest is
  never created for a signed-in-only poll.
- The creator always sees the results, whatever the visibility setting.
  "After voting" means the voter sees the results after casting a vote (and on
  later visits).

### Choice polls

- 2 to 30 options, each up to 200 characters; title up to 200, description up
  to 2,000 characters.
- Single select: exactly one option per vote. Multiple select: at least one,
  at most the maximum when set (2 to the number of options).
- Results: votes per option, percentage of voters, and the total number of
  voters. With names shown, each option lists its voters.

### Date polls

- 1 to 30 slots. A slot is a date (all day) or a date with a start time and an
  optional end time. All slots of a poll share the poll's time zone, chosen on
  the create form (defaulting to the browser's zone, sent with the form).
  Times are shown in the poll's time zone with its name.
- A vote answers every slot: yes, maybe, or no (no by default).
- Results: per slot the yes, maybe, and no counts, and the best slot (most yes,
  then most maybe, then earliest) marked. With names shown, a voter by slot
  table like a paper sign-up sheet.

### Editing and deleting

- The creator edits title, description, and options at any time.
- Options can be added at any time. Removing an option deletes the answers
  for it, after a confirmation that says how many votes it has. Changing a
  poll's type is not possible.
- Switching single to multiple select keeps the votes; switching multiple to
  single select is refused once a vote has more than one option.
- Date polls follow the same rules for slots: a slot row keeps its answers
  when its date or time changes, a cleared row removes the slot (with a
  confirmation when it has answers), and the time zone cannot change. A voter
  has no answer for a slot added later, which counts as no.
- A vote left without answers after a removal is deleted, so its voter can vote
  again. A lowered or new maximum applies to new votes only.
- Routes: `GET/POST /p/{slug}/edit` (with the poll's `version`),
  `GET/POST /p/{slug}/delete` (a confirmation page), both creator-only. The
  edit form lists the options with hidden IDs; a removal that has votes
  re-renders the form with a confirmation checkbox that names the votes.
- The creator deletes a poll with its votes.
- Administrators see all polls (title, creator, created, votes) and can delete
  one (`/admin/polls`, `POST /admin/polls/{slug}/delete`); every deletion is
  audited as `admin.poll.deleted`.

### Retention

- The template's guest cleanup removes guests older than
  `POLLVOTR_GUEST_RETENTION` that own nothing. It must also keep guests who
  created a poll or cast a vote: removing them would delete polls or change
  results.
- A poll is deleted automatically one year after it closed (deadline or
  manual close). An open poll without a deadline closes automatically one year
  after its last vote or edit, so every poll eventually ends.
- One month before the deletion (11 months after closing) the creator gets a
  mail: the poll's title and link, the deletion date, and that reopening the
  poll or extending its deadline cancels it. Guest creators have no email
  address and get no mail. Reopening resets the warning.
- A maintenance job (`poll_retention`, daily) closes idle polls, sends the
  due warnings (recording `retention_warned_at`, so each poll gets one mail),
  and deletes polls past one year; the administrator maintenance page shows
  its runs like the template's other jobs. A failed mail is retried on the next
  run, and a poll is never deleted unless its warning was sent at least 25
  days earlier or its creator has no email address.

### Abuse

- Anyone can make many guests from fresh browsers, so a public poll can be
  stuffed. The guest rate limit per client address is the only control; the
  poll page does not claim more. Polls needing trusted results should use
  signed-in accounts, which the "signed-in accounts only" option enforces.
- Poll creation is rate limited per account: 30 per hour (`poll.create`).
- Titles, descriptions, options, and names are user input rendered with
  `html/template`; no Markdown or HTML.

## Data model

Columns follow the template: `BIGINT GENERATED BY DEFAULT AS IDENTITY` keys,
`BIGINT` Unix-second timestamps, and a `version BIGINT` counter for the
template's optimistic locking on rows people edit.

```
polls
  id            BIGINT IDENTITY PRIMARY KEY
  slug          TEXT NOT NULL UNIQUE           -- 16 chars, Crockford base32
  creator_id    BIGINT NOT NULL REFERENCES users ON DELETE CASCADE
  kind          TEXT NOT NULL                  -- 'choice' | 'date'
  title         TEXT NOT NULL
  description   TEXT NOT NULL DEFAULT ''
  multi_select  BOOLEAN NOT NULL DEFAULT FALSE -- choice only
  max_choices   INTEGER                        -- choice + multi only
  time_zone     TEXT                           -- date only, IANA name
  results       TEXT NOT NULL                  -- 'always' | 'after_vote' | 'after_close'
  anonymous     BOOLEAN NOT NULL DEFAULT FALSE
  vote_change   BOOLEAN NOT NULL DEFAULT TRUE
  signed_in_only BOOLEAN NOT NULL DEFAULT FALSE
  deadline      BIGINT
  closed_at     BIGINT
  last_activity_at BIGINT NOT NULL            -- last vote or edit; idle auto-close
  retention_warned_at BIGINT
  created_at, updated_at BIGINT NOT NULL
  version       BIGINT NOT NULL DEFAULT 0

poll_options
  id            BIGINT IDENTITY PRIMARY KEY
  poll_id       BIGINT NOT NULL REFERENCES polls ON DELETE CASCADE
  position      INTEGER NOT NULL
  label         TEXT                           -- choice
  slot_date     DATE                           -- date
  starts_at     TIME                           -- date, NULL = all day
  ends_at       TIME                           -- date, optional, after starts_at
  UNIQUE (poll_id, position)

votes
  id            BIGINT IDENTITY PRIMARY KEY
  poll_id       BIGINT NOT NULL REFERENCES polls ON DELETE CASCADE
  user_id       BIGINT NOT NULL REFERENCES users ON DELETE CASCADE
  created_at, updated_at BIGINT NOT NULL
  version       BIGINT NOT NULL DEFAULT 0
  UNIQUE (poll_id, user_id)

vote_answers
  vote_id       BIGINT NOT NULL REFERENCES votes ON DELETE CASCADE
  option_id     BIGINT NOT NULL REFERENCES poll_options ON DELETE CASCADE
  answer        SMALLINT NOT NULL              -- choice: 2 (chosen); date: 2 yes, 1 maybe, 0 no
  PRIMARY KEY (vote_id, option_id)
```

Check constraints enforce the per-kind columns. Date slots store local date
and time with the poll's time zone, so a slot stays at "Tuesday 18:00" when
daylight saving time changes.

## Code areas

| Area | Files |
| --- | --- |
| Polls | `internal/service/poll*.go`, `internal/store/postgres/polls*.go`, `internal/adapter/http/poll*.go`, `templates/poll*.html`, catalogs `polls.json` |
| Votes and results | `internal/service/vote*.go`, `internal/store/postgres/votes*.go`, `internal/adapter/http/vote*.go`, `templates/vote*.html`, catalogs `votes.json` |
| Retention | `internal/service/poll_retention*.go`, its store queries, the maintenance job registration, mail text in catalogs `mail.json` |
| Admin polls | `internal/adapter/http/admin_polls*.go`, admin templates and `admin.json` entries |
