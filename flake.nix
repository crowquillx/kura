{
  description = "Kura: remote-native anime acquisition and library management";
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
  outputs = { self, nixpkgs }:
    let
      systems = [ "x86_64-linux" "aarch64-linux" ];
      forAll = f: nixpkgs.lib.genAttrs systems (s: f nixpkgs.legacyPackages.${s});
    in {
      devShells = forAll (pkgs: {
        default = pkgs.mkShell {
          packages = with pkgs; [
            go sqlc golangci-lint govulncheck nodejs_22 pnpm sqlite
            # scripts/check.sh: workflow and shell linting
            actionlint shellcheck
          ];
        };
      });
    };
}
