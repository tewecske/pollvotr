# Delivery Plan

How pollvotr's first version gets built. Product decisions and the data model
are in [design/polls.md](design/polls.md). Tasks become GitHub issues in
`tewecske/pollvotr` once the repository exists.

## Roles

As in calbooker: the main Claude Code session in this folder is the manager.
It briefs one subagent per issue (in its own git worktree), reviews the PR,
and merges it once CI is green; subagents never merge or push to `master`.
Subagents use Sonnet with lean briefs. Ask the owner whenever the design doc
does not decide something.

## Milestones

"After" lists what must be merged first. The work is mostly sequential; only
issues 3 and 4 can run side by side.

| # | Issue | Milestone | After | Lane |
| --- | --- | --- | --- | --- |
| 1 | Make it pollvotr: home and about pages, remove the template's guest workspace page | M1 Foundation | | solo |
| 2 | Choice polls: create (single or multiple select, maximum), share link, vote (guest created on first vote), results, My polls | M2 Polls | 1 | solo |
| 3 | Poll options: results visibility, anonymous, deadline, vote changes, signed-in only, close and reopen | M2 Polls | 2 | A |
| 4 | Date polls: slots with time zone, yes/maybe/no answers, results table, best slot | M2 Polls | 2 | B |
| 5 | Edit and delete polls, administrator poll list and deletion (audited), guest retention keeps poll creators and voters, poll creation rate limit | M2 Polls | 3, 4 | solo |
| 6 | Poll retention: idle auto-close, warning mail one month before, deletion one year after closing | M2 Polls | 5 | solo |
| 7 | Deploy: Hydra client, `modules/pollvotr.nix` in nixos-config, Cloudflare route `poll.200iq.link` to `127.0.0.1:28091` | M3 Release | 6 | manager |

Groups stay from the template, unused by polls for now (owner, 2026-12-19).

Issue 7 changes `~/nixos-config` and the server, so it needs the owner's
explicit yes at that point, like calbooker's deployment.

## Working rules for every subagent

1. Read `AGENTS.md`, `docs/architecture.md`, `docs/design/polls.md`, and the
   issue. Load the `samber/cc-skills-golang@golang-how-to` skill before Go
   work and the `daisyui` skill before templates.
2. Branch `issue-<N>-<slug>` from the latest `master`.
3. Migrations: until issue 7 deploys, migrations may be edited or squashed
   (nothing is installed anywhere yet); after that, never.
4. Every new message gets `en` and `hu` entries in the same area file.
5. Tests: unit tests for services and handlers (success, failure, and
   authorization), integration tests for store code, and a Playwright spec for
   the main path of the issue.
6. Before the PR: `make check`, `go test -race -shuffle=on ./...`,
   `go build ./...`, `make test-integration`, and the issue's Playwright spec.
7. Update the docs the change touches.
8. Stop only the processes you started, by PID.

## Local environment

| Checkout | Port | Database | Hydra client | Relay |
| --- | --- | --- | --- | --- |
| main | 8090 | `pollvotr` | `pollvotr-dev` | 4457 |
| A | 8091 | `pollvotr_a` | `pollvotr-dev-a` | 4458 |
| B | 8092 | `pollvotr_b` | `pollvotr-dev-b` | 4459 |

calbooker uses 8082 to 8085 and relays 4447 to 4450, so both apps can run at
once. Browser specs and `make dev-setup` need goweb's stack (`make db-up`,
`make sso-up`, `make run-provider` in `../goweb`): ask the owner to start it,
or for a yes to start it, before the first issue needs it.

## Status

| # | State |
| --- | --- |
| 1 | merged as #8 on 2026-12-19 |
| 2 | merged as #9 on 2026-12-19 |
| 3 | merged as #10 on 2026-12-19 |
| 4 | merged as #11 on 2026-12-19 |
| 5 | PR open (edit and delete polls, admin poll list, creation rate limit) |
| 6, 7 | not started |
