# Local Development

Pollvotr has no local sign-in: it always signs people in through the goweb
provider via Ory Hydra. Locally, PostgreSQL, Hydra, and the provider run from
the goweb checkout next to this one (`../goweb`, override with `GOWEB_DIR`).
Pollvotr uses goweb's PostgreSQL container with its own `pollvotr` database.

## Required tools

- Go 1.26.x; the repository pins toolchain `go1.26.5`
- `make`, `curl`
- Docker (for goweb's PostgreSQL and Hydra containers)
- Node.js 20+ and npm for the CSS build and browser specs
- A goweb checkout with its `.env` (goweb's `docs/local-development.md`)

## Layout

| Process | Address | Started from |
| --- | --- | --- |
| PostgreSQL (`goweb-postgres`) | `localhost:55432` | goweb: `make db-up` |
| Hydra (`goweb-hydra`) | issuer `http://127.0.0.1:4444`, admin `127.0.0.1:4445` | goweb: `make sso-up` |
| goweb provider | `http://localhost:8080` | goweb: `make run-provider` |
| pollvotr | `http://127.0.0.1:8090` | pollvotr: `make run` |

Pollvotr must use a different host name than the provider (cookies ignore
ports): the defaults use `127.0.0.1` for pollvotr and `localhost` for the
provider. Pollvotr's cookies are named `pollvotr_*`, so it can share a host
with goweb's own development client on port 8081.

The addresses follow goweb's `.env`: when goweb is set up for a tailnet
(`SSO_DEV_BIND`, `SSO_DEV_ISSUER_URL`, `SSO_DEV_PROVIDER_URL`,
`SSO_DEV_CLIENT_URL`), `make dev-setup` uses the same issuer and provider,
puts pollvotr on the goweb client's host with port 8090, and binds to
`SSO_DEV_BIND`. Hydra refuses back-channel calls to tailnet addresses, so in
that case the script also starts a loopback relay container named after the
client ID (`pollvotr-dev-backchannel-relay` on `127.0.0.1:4457` by default).
Override any of this with `POLLVOTR_DEV_URL`, `POLLVOTR_DEV_BIND`,
`POLLVOTR_DEV_ISSUER_URL`, and `POLLVOTR_DEV_PROVIDER_URL` (see
`scripts/dev-setup.sh`).

## Several checkouts at once

Each checkout (the main one and every git worktree) needs its own port,
database, Hydra client, and relay port so they can run and run browser specs
side by side. `make dev-setup` takes them from:

| Variable | Default | Meaning |
| --- | --- | --- |
| `POLLVOTR_DEV_URL` | goweb client host, port 8090 | where browsers reach this checkout; the port is also the listen port |
| `POLLVOTR_DEV_DATABASE` | `pollvotr` | database in goweb's PostgreSQL |
| `POLLVOTR_DEV_CLIENT_ID` | `pollvotr-dev` | Hydra client; also names the relay container `<client ID>-backchannel-relay` |
| `POLLVOTR_DEV_CLIENT_NAME` | `Pollvotr (development)` | client name the provider shows |
| `POLLVOTR_DEV_RELAY_PORT` | `4457` | loopback port of the back-channel relay (tailnet layout only) |

For example, a second worktree:

```sh
cp .env.example .env
POLLVOTR_DEV_URL=http://<tailnet host>:<free port> POLLVOTR_DEV_DATABASE=pollvotr_a \
  POLLVOTR_DEV_CLIENT_ID=pollvotr-dev-a POLLVOTR_DEV_RELAY_PORT=<free port> \
  make dev-setup GOWEB_DIR=/path/to/goweb
make run
```

Re-running `make dev-setup` replaces only that checkout's client and relay
container. Remove a worktree's relay with `docker rm -f
<client ID>-backchannel-relay` when the worktree goes away.

## First run

```sh
# in ../goweb
make db-up
make sso-up
make run-provider          # keep running

# in pollvotr
PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm ci
npm run build:css
cp .env.example .env
make dev-setup             # creates the pollvotr database, registers pollvotr-dev in Hydra, writes .env.local
make run
```

Open `http://127.0.0.1:8090/en/sign-in`, click sign in, and sign up or sign in
at the provider; you land back on pollvotr's home page. To make that account
a pollvotr administrator, see [first administrator](first-admin.md):

```sh
docker exec goweb-postgres psql -U goweb -d pollvotr -c "UPDATE users SET is_admin = TRUE, version = version + 1 WHERE email = 'you@example.test' AND is_admin = FALSE;"
```

`make dev-setup` is safe to re-run: it keeps the database and rotates the
client secret in `.env.local`. Re-run it after resetting Hydra's database.
`.env` and `.env.local` are git-ignored; only `.env.example` is committed.

Health check:

```sh
curl -i http://127.0.0.1:8090/healthz
```

## Tests

```sh
make check                              # CSS build, gofmt, vet, unit tests
go test -race -shuffle=on ./...
make test-integration                   # needs .env.local (make dev-setup)
make e2e                                # browser specs against the running stack
```

`make test-integration` runs the `integration` build tag against the database
in `.env.local`; every test works in its own throwaway schema. CI runs the same
tests against a throwaway PostgreSQL.

`make e2e` runs the Playwright specs in `tests/browser/` against the running
stack. They sign up new accounts at the provider; the revocation scenario also
needs a provider administrator in `POLLVOTR_BROWSER_PROVIDER_ADMIN_EMAIL` and
`_PASSWORD` (goweb's bootstrap administrator). The pollvotr URL, provider URL,
and client name come from the environment or `.env.local` (written by
`make dev-setup`); see `tests/README.md`.

### Playwright browsers

Browsers come from Nix, never from Playwright's downloader: home-manager sets
`PLAYWRIGHT_BROWSERS_PATH` to nixpkgs' `playwright-driver.browsers`. Never run
`npx playwright install`; install npm packages with
`PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm ci`.

`@playwright/test` is pinned exactly (`package.json`, currently `1.63.0`) to
the release whose bundled browser revisions match the directories in
`$PLAYWRIGHT_BROWSERS_PATH` (`chromium-1243`, `chromium_headless_shell-1243`,
`firefox-1543`, `webkit-2359`). The nixpkgs `playwright-driver` version number
can differ from the matching npm release, so compare revisions, not version
numbers. After a Nix update, re-check without downloading browsers:

```sh
ls "$PLAYWRIGHT_BROWSERS_PATH"
# browser revisions a candidate release expects (downloads only the npm tarball)
dir=$(mktemp -d) && (cd "$dir" && npm pack playwright-core@1.63.0 --silent >/dev/null \
  && tar -xzf playwright-core-*.tgz package/browsers.json && cat package/browsers.json)
```

Pick the release whose `chromium`, `chromium-headless-shell`, `firefox`, and
`webkit` revisions equal the directory suffixes, set it exactly in
`package.json`, and run `PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm install`. A
mismatch shows up as "Executable doesn't exist" when the specs start.

## Reading mail locally

Nothing in the template sends mail yet. When the app sends mail, point
`POLLVOTR_MAIL_RELAY=smtp://localhost:1025` at goweb's Mailpit (started by
goweb's `make db-up`, inbox at `http://127.0.0.1:8025`).

## Conventions

- Configuration comes only from environment variables through
  `internal/config`; startup fails without the database and SSO settings.
- Keep secrets out of shell history, source files, logs, and test output.
- Templates use DaisyUI 5 components; the Content-Security-Policy forbids
  inline scripts and styles, so scripts go in `static/app.js` and styles in
  `static/src/app.css` (rebuild with `npm run build:css`).
- Each feature area owns its files: routes in a `register<Area>Routes`
  function beside its handlers in `internal/adapter/http/<area>.go` (one call
  in `handler.go`), messages in `internal/locale/catalogs/<lang>/<area>.json`,
  and browser specs in `tests/browser/<area>.spec.ts` using
  `tests/browser/support/`. The catalog files of a language are merged at
  load; a message ID defined in two files fails startup and the tests.
