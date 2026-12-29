{
  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs, ... }:
    let
      forAllSystems =
        function:
        nixpkgs.lib.genAttrs [ "x86_64-linux" "aarch64-linux" ] (
          system: function nixpkgs.legacyPackages.${system}
        );
    in
    {
      devShells = forAllSystems (pkgs: {
        default = pkgs.mkShell {
          packages = [
            pkgs.quickshell
            pkgs.qt6.qtdeclarative
            pkgs.go
            self.packages.${pkgs.system}.claude-accounts
          ];
          # Qt has no platform theme on NixOS by default, so QIcon falls back to
          # hicolor and app icons come up empty. gtk3 makes it read
          # ~/.config/gtk-3.0/settings.ini, where the real theme (Papirus) lives.
          QT_QPA_PLATFORMTHEME = "gtk3";
          shellHook = ''
            echo "quickshell -p . to run"
          '';
        };
      });

      # `nix flake check` only *evaluates* packages/devShells, so a lock bump
      # that breaks the real build would still pass. These force a build.
      # The package is a shell wrapper that merely references quickshell in a
      # string, so quickshell is pulled in explicitly here.
      checks = forAllSystems (pkgs: {
        package = self.packages.${pkgs.system}.default;
        devShell = self.devShells.${pkgs.system}.default;
        quickshell = pkgs.quickshell;
      });

      packages = forAllSystems (pkgs: {
        # The logins behind the claude menu. Its tests run as part of the build.
        claude-accounts = pkgs.buildGoModule {
          pname = "claude-accounts";
          version = "0.1.0";
          src = ./claude-accounts;
          vendorHash = null;
          meta.mainProgram = "claude-accounts";
        };

        # `barbell` runs the bar; `barbell ipc ...` talks to it. The ipc
        # subcommand exists because quickshell addresses instances by config
        # path, and the store path changes every rebuild — nothing outside this
        # wrapper should ever need to know it.
        default = pkgs.writeShellScriptBin "barbell" ''
          export QT_QPA_PLATFORMTHEME=gtk3
          export PATH="$PATH:${self.packages.${pkgs.system}.claude-accounts}/bin"
          if [ "$1" = "ipc" ]; then
            shift
            exec ${pkgs.quickshell}/bin/quickshell ipc -p ${self} "$@"
          fi
          # Quickshell picks its network backend once, at startup, and drops
          # it for good if NetworkManager isn't on the bus at that moment
          # (mid nixos-rebuild switch, typically).
          ${pkgs.glib.bin}/bin/gdbus wait --system --timeout 10 org.freedesktop.NetworkManager || true
          exec ${pkgs.quickshell}/bin/quickshell -p ${self}
        '';
      });
    };
}
