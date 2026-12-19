# pollvotr

Polls shared by link: choice polls (single or multiple select) and date polls
(yes, maybe, or no per proposed slot). Anyone with the link votes, guests
included. Sign-in goes through the goweb single sign-on stack (Ory Hydra and
the goweb provider); pollvotr keeps no passwords. Started from
[goweb-template](https://github.com/tewecske/goweb-template); the design is in
[docs/design/polls.md](docs/design/polls.md) and the delivery plan in
[docs/plan.md](docs/plan.md).

## Requirements

- Go 1.26.x
- A goweb checkout next to this one (`../goweb`) for local PostgreSQL, Hydra, and the provider

## Run locally

```sh
# in ../goweb: make db-up && make sso-up && make run-provider
cp .env.example .env
make dev-setup     # pollvotr database + Hydra client, writes .env.local
make run           # http://127.0.0.1:8090
```

Full walkthrough: [local development](docs/local-development.md).
Health check: `GET /healthz`.

## Configuration

Configuration comes from environment variables (`internal/config`):

| Variable | Default |
| --- | --- |
| `POLLVOTR_ENV` | `development` (`development`, `test`, `production`) |
| `POLLVOTR_HTTP_ADDR` | `127.0.0.1:8090` |
| `POLLVOTR_PUBLIC_URL` | `http://127.0.0.1:8090` |
| `POLLVOTR_DATABASE_URL` | required; PostgreSQL URL of pollvotr's own database |
| `POLLVOTR_SSO_ISSUER_URL` | required; Hydra's public URL (OpenID Connect issuer). HTTPS in production |
| `POLLVOTR_SSO_CLIENT_ID` | required; client ID registered in Hydra |
| `POLLVOTR_SSO_CLIENT_SECRET` | required; client secret registered in Hydra |
| `POLLVOTR_SSO_REDIRECT_URL` | derived as `<POLLVOTR_PUBLIC_URL>/en/oauth/sso/callback` |
| `POLLVOTR_SSO_ACCOUNT_URL` | unset; the provider's account settings page linked from settings |
| `POLLVOTR_SESSION_COOKIE_SECURE` | `true` in production or when the public URL uses HTTPS, otherwise `false` |
| `POLLVOTR_SESSION_SECRET` | unset; at least 32 characters, required in production |
| `POLLVOTR_SESSION_LIFETIME` | `24h` (deployments use `8h`) |
| `POLLVOTR_GUEST_RETENTION` | `720h` (30 days) |
| `POLLVOTR_USAGE_RETENTION` | `2160h` (90 days) |
| `POLLVOTR_MAIL_RELAY` | unset; credential-free `smtp://` or `smtps://` relay. Production needs this or Resend; development keeps mail in memory |
| `POLLVOTR_RESEND_API_KEY` | unset; delivers mail through the Resend HTTP API instead (set only one). Production needs `POLLVOTR_MAIL_FROM` on a domain verified in Resend |
| `POLLVOTR_MAIL_FROM` | `no-reply@` plus the public URL host |
| `POLLVOTR_TRUSTED_PROXY` | unset; trusted proxy IP or CIDR, so rate limits and audit records use the client IP from `X-Forwarded-For` |

Secret values are redacted from formatting and JSON diagnostics.

## Verify

```sh
make check
go test -race -shuffle=on ./...
make test-integration   # against the local database
```

## Deploy

Pollvotr deploys next to an existing goweb deployment: copy-paste runbooks in
[deploy/](deploy/) (`PREPARE.txt`, then `SETUP.txt` or `SETUP-nix.txt`), the
NixOS module in [nix/module.nix](nix/module.nix) (`services.pollvotr`), and
the background in [docs/deployment.md](docs/deployment.md).

## Documentation

[Architecture](docs/architecture.md), [dependency policy](docs/dependency-policy.md),
[local development](docs/local-development.md), [deployment](docs/deployment.md),
[first administrator](docs/first-admin.md), [backup and retention](docs/backup-retention.md),
[threat model](docs/threat-model.md).

## License

GNU Affero General Public License v3.0; see [LICENSE](LICENSE).

## Credits

Theme icons use [Heroicons](https://github.com/tailwindlabs/heroicons) by
[Tailwind Labs](https://tailwindlabs.com), licensed under the
[MIT License](https://github.com/tailwindlabs/heroicons/blob/master/LICENSE).

Copyright (c) Tailwind Labs, Inc. The full license text is reproduced on the
application about page.
