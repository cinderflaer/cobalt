{ pkgs ? import <nixpkgs> {} }:

let
  runtimeLibs = with pkgs; [
    wayland
    libxkbcommon
    libGL
    vulkan-loader
    libx11
    libxcb
    libxcursor
    libxfixes
    libxi
    libxrandr
    libxinerama
    libxxf86vm
    fontconfig
    freetype
  ];
in
pkgs.mkShell {
  name = "cobalt-dev";

  nativeBuildInputs = with pkgs; [
    go
    pkg-config
    git
    gh
    gcc
    mpv
    yt-dlp
  ];

  buildInputs = runtimeLibs ++ (with pkgs; [
    wayland-protocols
    vulkan-headers
  ]);

  shellHook = ''
    export LD_LIBRARY_PATH="${pkgs.lib.makeLibraryPath runtimeLibs}''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    export CGO_ENABLED=1
  '';
}
