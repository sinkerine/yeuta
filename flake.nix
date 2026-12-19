{
  description = "Yeuta development shell";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/d5cc6833999746cffdfe0598f7bc801a57b887a9";

  outputs = { nixpkgs, ... }:
    let
      system = "x86_64-linux";
      pkgs = import nixpkgs { inherit system; };
    in {
      devShells.${system}.default = pkgs.mkShell {
        packages = with pkgs; [
          go_1_27 git git-lfs gcc pkg-config postgresql_18
          chromium firefox chromedriver geckodriver exiftool just golangci-lint
          xorg-server xdotool imagemagick tesseract
          gtk4 webkitgtk_6_0 vulkan-loader vulkan-tools
        ];

        shellHook = ''
          workspace="$(basename "$(git rev-parse --show-toplevel)")"
          export YEUTA_SCRATCH="''${XDG_CACHE_HOME:-$HOME/.cache}/dev-scratch/yeuta/$workspace"
          export GOCACHE="$YEUTA_SCRATCH/go-build"
          export GOMODCACHE="$YEUTA_SCRATCH/go-mod"
          export GOTOOLCHAIN=local
          mkdir -p "$GOCACHE" "$GOMODCACHE"
          # Pure-Go mygo loads native libraries by soname. The Vulkan loader
          # discovers the host ICD; the shell does not ship a GPU driver.
          export LD_LIBRARY_PATH="${pkgs.lib.makeLibraryPath (with pkgs; [ gtk4 webkitgtk_6_0 vulkan-loader glib cairo gdk-pixbuf pango libx11 libsoup_3 ])}''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
          unset workspace
        '';
      };
    };
}
