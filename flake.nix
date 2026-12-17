{
  description = "Nix flake for open-chat: self-hosted chat server with embedded AI bots, tools and integrations";

  inputs = {
    # msgmate-io/open-chat-go-ci#1695: do NOT use `github:NixOS/nixpkgs/...`.
    # The `github:` scheme resolves the rev through
    # `https://api.github.com/repos/NixOS/nixpkgs/tarball/<rev>`, which needs
    # auth on this instance and 401s. A plain archive URL is fetched by Nix's
    # tarball fetcher from github.com/codeload without any GitHub credential.
    nixpkgs.url = "https://github.com/NixOS/nixpkgs/archive/20b1ddd1aa5ace70c9468305030aa4f9ef79671b.tar.gz";
  };

  outputs =
    { self, nixpkgs, ... }:
    let
      systems = [
        "x86_64-linux"
        "aarch64-linux"
        "x86_64-darwin"
        "aarch64-darwin"
      ];
      forAllSystems = nixpkgs.lib.genAttrs systems;
      open-chat = system: nixpkgs.legacyPackages.${system}.callPackage ./nix/package.nix { };
      open-chat-desktop =
        system: nixpkgs.legacyPackages.${system}.callPackage ./nix/open-chat-desktop.nix { };
      # The core desktop release is currently published for Linux amd64 only.
      desktopSystems = [ "x86_64-linux" ];
    in
    {
      packages = forAllSystems (
        system:
        {
          open-chat = open-chat system;
          default = self.packages.${system}.open-chat;
        }
        // nixpkgs.lib.optionalAttrs (builtins.elem system desktopSystems) {
          open-chat-desktop = open-chat-desktop system;
        }
      );

      apps = forAllSystems (
        system:
        let
          app = {
            type = "app";
            program = "${self.packages.${system}.open-chat}/bin/open-chat";
            meta.description = "Run the open-chat server";
          };
        in
        {
          default = app;
          open-chat = app;
        }
        // nixpkgs.lib.optionalAttrs (builtins.elem system desktopSystems) {
          open-chat-desktop = {
            type = "app";
            program = "${self.packages.${system}.open-chat-desktop}/bin/open-chat-desktop";
            meta.description = "Run the Open-Chat core desktop client";
          };
        }
      );

      overlays.default =
        final: prev:
        {
          open-chat = open-chat final.stdenv.hostPlatform.system;
        }
        // nixpkgs.lib.optionalAttrs (builtins.elem final.stdenv.hostPlatform.system desktopSystems) {
          open-chat-desktop = open-chat-desktop final.stdenv.hostPlatform.system;
        };

      nixosModules = {
        open-chat = import ./nix/nixos-module.nix;
        default = self.nixosModules.open-chat;
      };

      checks = forAllSystems (
        system:
        let
          pkgs = nixpkgs.legacyPackages.${system};
          nixosEval = nixpkgs.lib.nixosSystem {
            inherit system;
            modules = [
              self.nixosModules.open-chat
              {
                services.open-chat.enable = true;
                system.stateVersion = "24.11";
              }
            ];
          };
        in
        {
          open-chat = self.packages.${system}.open-chat;
          nixos-module-eval = pkgs.writeText "open-chat-execstart" (
            nixosEval.config.systemd.services.open-chat.serviceConfig.ExecStart
          );
        }
      );
    };
}