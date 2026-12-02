{
  description = "GoAT C to Go assembly translator";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { self, nixpkgs }:
    let
      forAllSystems = nixpkgs.lib.genAttrs [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      # GoAT emits ELF objects even on Darwin; use GNU objdump, not otool.
      tools = pkgs: [ pkgs.clang pkgs.binutils-unwrapped-all-targets ];
    in
    {
      packages = forAllSystems (system:
        let pkgs = nixpkgs.legacyPackages.${system}; in rec {
          goat = pkgs.buildGoModule {
            pname = "goat";
            version = self.shortRev or "dev";
            src = self;
            vendorHash = "sha256-/k1YTrxctYP4L9tWxvfpI32B35I5LtLfSLiBerl0EPo=";
            subPackages = [ "." ];
            nativeBuildInputs = [ pkgs.makeWrapper ];
            postInstall = ''
              wrapProgram $out/bin/goat --prefix PATH : ${pkgs.lib.makeBinPath (tools pkgs)}
            '';
            meta.mainProgram = "goat";
          };
          default = goat;
        });

      devShells = forAllSystems (system:
        let pkgs = nixpkgs.legacyPackages.${system}; in {
          default = pkgs.mkShell {
            packages = [ pkgs.go ] ++ tools pkgs;
          };
        });

      checks = forAllSystems (system:
        let pkgs = nixpkgs.legacyPackages.${system}; in {
          native-generation = pkgs.runCommand "goat-native-generation" {
            nativeBuildInputs = [ self.packages.${system}.goat ];
          } ''
            mkdir generated
            cp ${./tests/src/universal.c} universal.c
            goat universal.c -o generated
            test -s generated/universal.go
            test -s generated/universal.s
            touch $out
          '';
        });
    };
}
