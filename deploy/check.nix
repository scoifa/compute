{
  nixpkgs,
  system,
  module,
}:
let
  pkgs = nixpkgs.legacyPackages.${system};
  evaluated = nixpkgs.lib.nixosSystem {
    inherit system;
    modules = [
      module
      {
        system.stateVersion = "26.11";
        services.scoifa-compute = {
          coordinator = {
            enable = true;
            listen = "127.0.0.1:8443";
            adminTokenFile = "/run/secrets/example-admin";
            tlsCertificateFile = "/run/secrets/example-cert";
            tlsKeyFile = "/run/secrets/example-key";
          };
          worker = {
            enable = true;
            url = "https://[::1]:8443";
            tokenFile = "/run/secrets/example-worker";
            cpu = 2;
            concurrency = 2;
            memoryMiB = 96;
          };
        };
      }
    ];
  };
  units = evaluated.config.systemd.services;
  coordinator = units.scoifa-coordinator.serviceConfig;
  worker = units.scoifa-worker.serviceConfig;
in
assert nixpkgs.lib.hasInfix "--admin-token %d/admin" coordinator.ExecStart;
assert nixpkgs.lib.hasInfix "--url https://[::1]:8443" worker.ExecStart;
assert coordinator.StateDirectory == "scoifa-coordinator";
assert worker.User == "scoifa-worker";
assert worker.CPUQuota == "200%" && worker.MemoryMax == "96M";
pkgs.runCommand "scoifa-compute-unit-config" { } "touch $out"
