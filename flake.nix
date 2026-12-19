{
  description = "SCOIFA Compute volunteer workload coordinator and worker";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-26.11";

  outputs =
    { self, nixpkgs }:
    let
      inherit (nixpkgs) lib;
      eachSystem = lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
      ];
      build =
        pkgs:
        pkgs.buildGo126Module {
          pname = "scoifa-compute";
          version = "0.1.0";
          src = lib.fileset.toSource {
            root = ./.;
            fileset = lib.fileset.unions [
              ./cmd
              ./go.mod
              ./go.sum
              ./internal
            ];
          };
          vendorHash = "sha256-fqXpr9fV1jeT7503uAjb4jjNPlXfESFnXr7/Uc83d4o=";
          subPackages = [
            "cmd/compute"
            "cmd/coordinator"
            "cmd/worker"
          ];
          checkPhase = ''
            runHook preCheck
            go test ./...
            runHook postCheck
          '';
          doCheck = pkgs.stdenv.buildPlatform.canExecute pkgs.stdenv.hostPlatform;
          env.CGO_ENABLED = "0";
          meta = {
            license = lib.licenses.mit;
            mainProgram = "compute";
          };
        };
    in
    {
      packages = eachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          package = build pkgs;
        in
        {
          default = package;
          coordinatorImage = pkgs.dockerTools.buildLayeredImage {
            name = "scoifa-compute-coordinator";
            tag = "0.1.0";
            contents = [
              package
              pkgs.cacert
            ];
            config = {
              Entrypoint = [ "/bin/coordinator" ];
              User = "65532:65532";
              WorkingDir = "/state";
              ExposedPorts."8443/tcp" = { };
            };
          };
        }
        // lib.optionalAttrs (system == "x86_64-linux") {
          arm64 = build pkgs.pkgsCross.aarch64-multiplatform;
        }
      );
      checks = eachSystem (system: {
        unitConfiguration = import ./deploy/check.nix {
          inherit nixpkgs system;
          module = self.nixosModules.default;
        };
      });
      devShells = eachSystem (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
        in
        {
          default = pkgs.mkShell {
            packages = [
              pkgs.go_1_26
              pkgs.openssl
              pkgs.python3
            ];
            GOTOOLCHAIN = "local";
          };
        }
      );
      formatter = eachSystem (system: nixpkgs.legacyPackages.${system}.nixfmt-tree);
      nixosModules.default = import ./deploy/nixos.nix self;
    };
}
