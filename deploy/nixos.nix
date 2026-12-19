flake:
{
  config,
  lib,
  pkgs,
  ...
}:
let
  cfg = config.services.scoifa-compute;
  inherit (lib)
    mkEnableOption
    mkIf
    mkMerge
    mkOption
    types
    ;
  credential =
    description:
    mkOption {
      type = types.str;
      inherit description;
    };
  privatePath = p: lib.hasPrefix "/" p && !lib.hasPrefix "/nix/store/" p;
  service =
    name: extra:
    {
      User = name;
      Group = name;
      StateDirectory = name;
      StateDirectoryMode = "0700";
      UMask = "0077";
      Restart = "on-failure";
      RestartSec = "5s";
      NoNewPrivileges = true;
      ProtectSystem = "strict";
      ProtectHome = true;
      PrivateTmp = true;
      PrivateDevices = true;
      ProtectKernelTunables = true;
      ProtectKernelModules = true;
      ProtectControlGroups = true;
      RestrictAddressFamilies = [
        "AF_UNIX"
        "AF_INET"
        "AF_INET6"
      ];
      TasksMax = 64;
      MemorySwapMax = 0;
    }
    // extra;
in
{
  options.services.scoifa-compute = {
    package = mkOption {
      type = types.package;
      default = flake.packages.${pkgs.stdenv.hostPlatform.system}.default;
      description = "Pinned SCOIFA Compute binaries.";
    };
    coordinator = {
      enable = mkEnableOption "the SCOIFA Compute coordinator";
      listen = mkOption {
        type = types.strMatching "([a-zA-Z0-9.-]+|[[][0-9a-fA-F:]+[]]):[0-9]+";
        default = "127.0.0.1:8443";
        description = "HTTPS listener. Use an approved compute ingress address.";
      };
      adminTokenFile = credential "Private administrator token file.";
      tlsCertificateFile = credential "TLS certificate chain file.";
      tlsKeyFile = credential "TLS private key file.";
    };
    worker = {
      enable = mkEnableOption "the SCOIFA Compute worker";
      url = mkOption {
        type = types.strMatching "https://([a-zA-Z0-9.-]+|[[][0-9a-fA-F:]+[]])(:[0-9]+)?/?";
        description = "Coordinator HTTPS origin.";
      };
      tokenFile = credential "Private enrolled worker token file.";
      caFile = mkOption {
        type = types.nullOr types.str;
        default = null;
        description = "Optional private CA certificate file.";
      };
      cpu = mkOption {
        type = types.ints.between 1 16;
        default = 1;
        description = "Maximum CPU parallelism in cores.";
      };
      concurrency = mkOption {
        type = types.ints.between 1 16;
        default = 1;
        description = "Maximum simultaneous tiles.";
      };
      memoryMiB = mkOption {
        type = types.ints.between 32 4096;
        default = 64;
        description = "Worker unit memory ceiling in mebibytes.";
      };
    };
  };

  config = mkMerge [
    (mkIf cfg.coordinator.enable {
      assertions = [
        {
          assertion = privatePath cfg.coordinator.adminTokenFile && privatePath cfg.coordinator.tlsKeyFile;
          message = "Compute administrator token and TLS key must be absolute paths outside the Nix store.";
        }
      ];
      users.groups.scoifa-coordinator = { };
      users.users.scoifa-coordinator = {
        isSystemUser = true;
        group = "scoifa-coordinator";
      };
      systemd.services.scoifa-coordinator = {
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        serviceConfig = service "scoifa-coordinator" {
          LoadCredential = [
            "admin:${cfg.coordinator.adminTokenFile}"
            "cert:${cfg.coordinator.tlsCertificateFile}"
            "key:${cfg.coordinator.tlsKeyFile}"
          ];
          ExecStart = "${cfg.package}/bin/coordinator --listen ${cfg.coordinator.listen} --db /var/lib/scoifa-coordinator/state.db --admin-token %d/admin --cert %d/cert --key %d/key";
          CPUQuota = "100%";
          MemoryMax = "192M";
        };
      };
    })
    (mkIf cfg.worker.enable {
      assertions = [
        {
          assertion = privatePath cfg.worker.tokenFile;
          message = "Compute worker token must be an absolute path outside the Nix store.";
        }
        {
          assertion =
            cfg.worker.concurrency <= cfg.worker.cpu && cfg.worker.memoryMiB >= 32 * cfg.worker.concurrency;
          message = "Compute worker limits must provide one core and 32 MiB per simultaneous tile.";
        }
      ];
      users.groups.scoifa-worker = { };
      users.users.scoifa-worker = {
        isSystemUser = true;
        group = "scoifa-worker";
      };
      systemd.services.scoifa-worker = {
        wantedBy = [ "multi-user.target" ];
        after = [ "network-online.target" ];
        wants = [ "network-online.target" ];
        serviceConfig = service "scoifa-worker" {
          LoadCredential = [
            "worker:${cfg.worker.tokenFile}"
          ]
          ++ lib.optional (cfg.worker.caFile != null) "ca:${cfg.worker.caFile}";
          ExecStart =
            "${cfg.package}/bin/worker --url ${cfg.worker.url} --token %d/worker --state /var/lib/scoifa-worker --cpu ${toString cfg.worker.cpu} --concurrency ${toString cfg.worker.concurrency} --memory ${toString cfg.worker.memoryMiB}"
            + lib.optionalString (cfg.worker.caFile != null) " --ca %d/ca";
          CPUQuota = "${toString (100 * cfg.worker.cpu)}%";
          MemoryMax = "${toString cfg.worker.memoryMiB}M";
        };
      };
    })
  ];
}
