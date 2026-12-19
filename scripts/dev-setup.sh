#!/bin/sh
# Prepares local development against the goweb single sign-on stack: creates
# the pollvotr database in goweb's PostgreSQL container and (re)registers the
# development client in goweb's Hydra container, then prints the settings
# `make dev-setup` writes to the git-ignored .env.local. Re-running is safe; it
# keeps the database and rotates the client secret.
#
# Needs, from the goweb checkout (GOWEB_DIR, default ../goweb):
#   make db-up        PostgreSQL (container goweb-postgres)
#   make sso-up       Hydra (container goweb-hydra)
#   make run-provider the provider
#
# Addresses come from goweb's .env (SSO_DEV_*), so pollvotr follows the same
# loopback or tailnet layout as goweb's development client. Override with:
#   POLLVOTR_DEV_URL           where browsers reach pollvotr; default: the
#                               goweb client host (SSO_DEV_CLIENT_URL) on port
#                               8090, else http://127.0.0.1:8090
#   POLLVOTR_DEV_BIND          listen address; default SSO_DEV_BIND, else 127.0.0.1
#   POLLVOTR_DEV_ISSUER_URL    default SSO_DEV_ISSUER_URL, else http://127.0.0.1:4444
#   POLLVOTR_DEV_PROVIDER_URL  default SSO_DEV_PROVIDER_URL, else http://localhost:8080
#   POLLVOTR_DEV_DATABASE      database name; default pollvotr
#   POLLVOTR_DEV_CLIENT_ID     Hydra client ID; default pollvotr-dev
#   POLLVOTR_DEV_CLIENT_NAME   Hydra client name the provider shows;
#                               default "Pollvotr (development)"
#   POLLVOTR_DEV_RELAY_PORT    loopback port of the back-channel relay;
#                               default 4457
#
# Hydra only calls loopback and private addresses, so when pollvotr listens
# elsewhere (a tailnet address) this starts a loopback relay container,
# <client ID>-backchannel-relay on 127.0.0.1:<relay port>, for back-channel
# logout. Give each checkout its own port, database, client ID, and relay
# port so several can run at once (docs/local-development.md).
set -eu

goweb_dir="${GOWEB_DIR:-../goweb}"
[ -f "$goweb_dir/.env" ] || { echo "no $goweb_dir/.env; set GOWEB_DIR to the goweb checkout and run its make db-up first" >&2; exit 2; }
# Read goweb's settings in a subshell so they never override the ones above.
goweb_env() { (set -a; . "$goweb_dir/.env" >/dev/null 2>&1; eval "printf '%s' \"\${$1:-}\""); }

pg_user="$(goweb_env POSTGRES_USER)"; pg_user="${pg_user:-goweb}"
pg_password="$(goweb_env POSTGRES_PASSWORD)"; pg_password="${pg_password:-goweb}"
pg_db="$(goweb_env POSTGRES_DB)"; pg_db="${pg_db:-goweb}"
pg_port="$(goweb_env POSTGRES_PORT)"; pg_port="${pg_port:-55432}"
dev_bind="$(goweb_env SSO_DEV_BIND)"
dev_issuer="$(goweb_env SSO_DEV_ISSUER_URL)"
dev_provider="$(goweb_env SSO_DEV_PROVIDER_URL)"
dev_client="$(goweb_env SSO_DEV_CLIENT_URL)"

default_url="http://127.0.0.1:8090"
if [ -n "$dev_client" ]; then
	default_url="${dev_client%:*}:8090"
fi
app_url="${POLLVOTR_DEV_URL:-$default_url}"
app_url="${app_url%/}"
case "$app_url" in
http://*:[0-9]* | https://*:[0-9]*) ;;
*) echo "POLLVOTR_DEV_URL must include a port, for example http://127.0.0.1:8090" >&2; exit 2 ;;
esac
port="${app_url##*:}"
bind="${POLLVOTR_DEV_BIND:-${dev_bind:-127.0.0.1}}"
issuer_url="${POLLVOTR_DEV_ISSUER_URL:-${dev_issuer:-http://127.0.0.1:4444}}"
provider_url="${POLLVOTR_DEV_PROVIDER_URL:-${dev_provider:-http://localhost:8080}}"
client_id="${POLLVOTR_DEV_CLIENT_ID:-pollvotr-dev}"
client_name="${POLLVOTR_DEV_CLIENT_NAME:-Pollvotr (development)}"
db_name="${POLLVOTR_DEV_DATABASE:-pollvotr}"
relay_port="${POLLVOTR_DEV_RELAY_PORT:-4457}"

case "$client_id" in
'' | *[!A-Za-z0-9_.-]* | [!A-Za-z0-9]*) echo "POLLVOTR_DEV_CLIENT_ID may contain only letters, digits, '_', '.', and '-', and must start with a letter or digit" >&2; exit 2 ;;
esac
case "$db_name" in
'' | *[!a-z0-9_]* | [!a-z_]*) echo "POLLVOTR_DEV_DATABASE may contain only a-z, 0-9, and '_', and must not start with a digit" >&2; exit 2 ;;
esac
case "$client_name" in
'' | *"'"* | *'
'*) echo "POLLVOTR_DEV_CLIENT_NAME must be one line without single quotes" >&2; exit 2 ;;
esac
case "$relay_port" in
'' | *[!0-9]*) echo "POLLVOTR_DEV_RELAY_PORT must be a port number" >&2; exit 2 ;;
esac
if [ "$relay_port" -lt 1 ] || [ "$relay_port" -gt 65535 ]; then
	echo "POLLVOTR_DEV_RELAY_PORT must be between 1 and 65535" >&2; exit 2
fi
relay_name="$client_id-backchannel-relay"

echo "SELECT 'CREATE DATABASE $db_name' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '$db_name') \\gexec" |
	docker exec -i goweb-postgres psql -X -q -v ON_ERROR_STOP=1 -U "$pg_user" -d "$pg_db" >/dev/null
echo "database $db_name ready" >&2

backchannel="http://127.0.0.1:$port/oauth/sso/backchannel-logout"
if [ "$bind" != "127.0.0.1" ]; then
	docker rm -f "$relay_name" >/dev/null 2>&1 || true
	if [ "$client_id" = "pollvotr-dev" ]; then
		# The relay's name before it was derived from the client ID.
		docker rm -f pollvotr-backchannel-relay >/dev/null 2>&1 || true
	fi
	docker run -d --name "$relay_name" --network host alpine/socat:1.8.0.3 \
		"TCP-LISTEN:$relay_port,bind=127.0.0.1,fork,reuseaddr" "TCP:$bind:$port" >/dev/null
	backchannel="http://127.0.0.1:$relay_port/oauth/sso/backchannel-logout"
	echo "back-channel relay $relay_name 127.0.0.1:$relay_port -> $bind:$port started" >&2
fi

secret="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
hydra() { docker exec goweb-hydra hydra --endpoint http://127.0.0.1:4445 "$@"; }
hydra delete oauth2-client "$client_id" >/dev/null 2>&1 || true
hydra create oauth2-client \
	--id "$client_id" \
	--secret "$secret" \
	--name "$client_name" \
	--grant-type authorization_code \
	--response-type code \
	--scope openid,email,profile \
	--token-endpoint-auth-method client_secret_basic \
	--redirect-uri "$app_url/en/oauth/sso/callback" \
	--post-logout-callback "$app_url/en/sign-in" \
	--backchannel-logout-callback "$backchannel" \
	--backchannel-logout-session-required \
	--skip-consent \
	--skip-logout-consent \
	--format json >/dev/null
echo "registered $client_id for $app_url" >&2

cat <<ENV
# Generated by scripts/dev-setup.sh; overrides .env for make run. Re-run
# make dev-setup after Hydra's database is reset.
POLLVOTR_HTTP_ADDR=$bind:$port
POLLVOTR_PUBLIC_URL=$app_url
POLLVOTR_DATABASE_URL=postgres://$pg_user:$pg_password@localhost:$pg_port/$db_name?sslmode=disable
POLLVOTR_SSO_ISSUER_URL=$issuer_url
POLLVOTR_SSO_CLIENT_ID=$client_id
POLLVOTR_SSO_CLIENT_SECRET=$secret
POLLVOTR_SSO_ACCOUNT_URL=$provider_url/en/account/settings
# Browser specs (make e2e, tests/browser/support/env.ts).
POLLVOTR_BROWSER_PROVIDER_URL=$provider_url
POLLVOTR_BROWSER_CLIENT_NAME='$client_name'
ENV
