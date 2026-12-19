# NixOS module for pollvotr (docs/deployment.md): one container on the host
# network, bound to loopback, next to the Hydra and provider containers of the
# goweb module (services.goweb), plus an optional Cloudflare Tunnel route and
# PostgreSQL role. Secrets never enter the Nix store: the container reads an
# environment file at run time (for example a sops-nix secret path).
{ config, lib, ... }:

let
  cfg = config.services.pollvotr;
  inherit (lib) mkOption mkEnableOption mkIf types;

  backend = config.virtualisation.oci-containers.backend;
  unit = "${backend}-pollvotr.service";

  hostOf = url: lib.head (lib.splitString "/" (lib.removePrefix "https://" url));

  postgresUnits = if config.systemd.targets ? postgresql then [ "postgresql.target" ] else [ "postgresql.service" ];

  # Defaults follow the goweb module when it is imported on the same host.
  goweb = config.services.goweb or { };
in
{
  options.services.pollvotr = {
    enable = mkEnableOption "pollvotr";

    image = mkOption {
      type = types.str;
      example = "ghcr.io/tewecske/pollvotr:sha-0123456789abcdef0123456789abcdef01234567";
      description = "pollvotr image. Pin a commit tag.";
    };

    publicUrl = mkOption {
      type = types.str;
      example = "https://pollvotr.example.com";
      description = "pollvotr's public URL (https, no trailing slash).";
    };

    port = mkOption {
      type = types.port;
      default = 28091;
      description = "Loopback port pollvotr listens on.";
    };

    issuerUrl = mkOption {
      type = types.str;
      default = goweb.issuerUrl or "";
      defaultText = lib.literalExpression "config.services.goweb.issuerUrl";
      example = "https://sso.example.com";
      description = "Hydra's public URL, the OpenID Connect issuer.";
    };

    providerUrl = mkOption {
      type = types.str;
      default = goweb.providerUrl or "";
      defaultText = lib.literalExpression "config.services.goweb.providerUrl";
      example = "https://auth.example.com";
      description = "The goweb provider's public URL; pollvotr links to its account page.";
    };

    mailFrom = mkOption {
      type = types.str;
      default = goweb.mailFrom or "";
      defaultText = lib.literalExpression "config.services.goweb.mailFrom";
      example = "no-reply@example.com";
      description = "Sender address on a domain verified in Resend.";
    };

    sessionLifetime = mkOption {
      type = types.str;
      default = "8h";
      description = "Session lifetime. Short, because a session that missed a back-channel logout stays valid until it expires.";
    };

    environmentFile = mkOption {
      type = types.path;
      example = "/run/secrets/pollvotr-env";
      description = "File with POLLVOTR_DATABASE_URL, POLLVOTR_SESSION_SECRET, POLLVOTR_RESEND_API_KEY, POLLVOTR_SSO_CLIENT_ID, and POLLVOTR_SSO_CLIENT_SECRET.";
    };

    extraEnvironment = mkOption {
      type = types.attrsOf types.str;
      default = { };
      description = "Extra non-secret environment variables for the container.";
    };

    registryLogin = mkOption {
      default = null;
      description = "Credentials for pulling a private image from ghcr.io.";
      type = types.nullOr (types.submodule {
        options = {
          username = mkOption { type = types.str; };
          passwordFile = mkOption { type = types.path; };
        };
      });
    };

    database = {
      manage = mkEnableOption "creating the pollvotr PostgreSQL role and database and setting its password";
      passwordFile = mkOption {
        type = types.nullOr types.path;
        default = null;
        description = "File with the pollvotr role's password. Required when database.manage is on.";
      };
    };

    cloudflared.tunnelId = mkOption {
      type = types.nullOr types.str;
      default = null;
      example = "00000000-0000-0000-0000-000000000000";
      description = "Adds pollvotr's host to this existing Cloudflare Tunnel (the one services.goweb.cloudflared configures).";
    };
  };

  config = mkIf cfg.enable (lib.mkMerge [
    {
      assertions = [
        {
          assertion = lib.all (url: lib.hasPrefix "https://" url) [ cfg.publicUrl cfg.issuerUrl cfg.providerUrl ];
          message = "services.pollvotr: publicUrl, issuerUrl, and providerUrl must be https URLs.";
        }
        {
          assertion = cfg.mailFrom != "";
          message = "services.pollvotr: set mailFrom.";
        }
        {
          assertion = !cfg.database.manage || (config.services.postgresql.enable && cfg.database.passwordFile != null);
          message = "services.pollvotr.database.manage needs services.postgresql.enable and database.passwordFile.";
        }
      ];

      virtualisation.oci-containers.containers.pollvotr = {
        image = cfg.image;
        environment = {
          POLLVOTR_ENV = "production";
          POLLVOTR_HTTP_ADDR = "127.0.0.1:${toString cfg.port}";
          POLLVOTR_PUBLIC_URL = cfg.publicUrl;
          POLLVOTR_SESSION_COOKIE_SECURE = "true";
          POLLVOTR_TRUSTED_PROXY = "127.0.0.1";
          POLLVOTR_SESSION_LIFETIME = cfg.sessionLifetime;
          POLLVOTR_SSO_ISSUER_URL = cfg.issuerUrl;
          POLLVOTR_SSO_ACCOUNT_URL = "${cfg.providerUrl}/en/account/settings";
          POLLVOTR_MAIL_FROM = cfg.mailFrom;
        } // cfg.extraEnvironment;
        environmentFiles = [ cfg.environmentFile ];
        extraOptions = [ "--network=host" "--read-only" "--cap-drop=ALL" "--security-opt=no-new-privileges" ];
      } // lib.optionalAttrs (cfg.registryLogin != null) {
        login = {
          registry = "ghcr.io";
          inherit (cfg.registryLogin) username passwordFile;
        };
      };
    }

    (mkIf (cfg.cloudflared.tunnelId != null) {
      services.cloudflared.tunnels.${cfg.cloudflared.tunnelId}.ingress.${hostOf cfg.publicUrl} = "http://127.0.0.1:${toString cfg.port}";
    })

    (mkIf cfg.database.manage {
      systemd.services.pollvotr-db-init = {
        description = "Create the pollvotr PostgreSQL role and database";
        wantedBy = [ "multi-user.target" ];
        requires = postgresUnits;
        after = postgresUnits;
        before = [ unit ];
        serviceConfig = {
          Type = "oneshot";
          RemainAfterExit = true;
          User = "postgres";
          LoadCredential = [ "pollvotr:${toString cfg.database.passwordFile}" ];
        };
        # Idempotent: creates what is missing, resets the role's password to the
        # file's value, and lets only the role connect to its database.
        script = ''
          ${config.services.postgresql.package}/bin/psql -X -v ON_ERROR_STOP=1 -d postgres <<'SQL'
          \set pw `cat "$CREDENTIALS_DIRECTORY/pollvotr"`
          SELECT 'CREATE ROLE "pollvotr" LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'pollvotr') \gexec
          ALTER ROLE "pollvotr" PASSWORD :'pw';
          SELECT 'CREATE DATABASE "pollvotr" OWNER "pollvotr"' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'pollvotr') \gexec
          REVOKE CONNECT ON DATABASE "pollvotr" FROM PUBLIC;
          SQL
        '';
      };
      systemd.services.${lib.removeSuffix ".service" unit} = {
        requires = [ "pollvotr-db-init.service" ];
        after = [ "pollvotr-db-init.service" ];
      };
    })
  ]);
}
