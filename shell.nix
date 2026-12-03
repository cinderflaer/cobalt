{ pkgs ? import <nixpkgs> {} }:

let
  gstPlugins = with pkgs.gst_all_1; [
    gstreamer
    gst-plugins-base
    gst-plugins-good
    gst-plugins-bad
    gst-plugins-ugly
    gst-libav
  ];

  webkitGtkLibs = with pkgs; [
    gtk4
    webkitgtk_6_0
    glib
    cairo
    pango
    gdk-pixbuf
    graphene
    libsoup_3
    glib-networking
    gsettings-desktop-schemas
    adwaita-icon-theme
    cacert
  ] ++ gstPlugins;

  runtimeLibs = (with pkgs; [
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
  ]) ++ webkitGtkLibs;

  gstPluginPath = pkgs.lib.concatMapStringsSep ":" (p: "${pkgs.lib.getLib p}/lib/gstreamer-1.0") gstPlugins;
  xdgDataDirs = pkgs.lib.concatStringsSep ":" [
    "${pkgs.gsettings-desktop-schemas}/share/gsettings-schemas/${pkgs.gsettings-desktop-schemas.name}"
    "${pkgs.gtk4}/share/gsettings-schemas/${pkgs.gtk4.name}"
    "${pkgs.gsettings-desktop-schemas}/share"
    "${pkgs.gtk4}/share"
    "${pkgs.adwaita-icon-theme}/share"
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
    gst_all_1.gstreamer
  ];

  buildInputs = runtimeLibs ++ (with pkgs; [
    wayland-protocols
    vulkan-headers
  ]);

  shellHook = ''
    export LD_LIBRARY_PATH="${pkgs.lib.makeLibraryPath runtimeLibs}''${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"
    export GIO_EXTRA_MODULES="${pkgs.lib.getLib pkgs.glib-networking}/lib/gio/modules"
    export GST_PLUGIN_SYSTEM_PATH_1_0="${gstPluginPath}''${GST_PLUGIN_SYSTEM_PATH_1_0:+:$GST_PLUGIN_SYSTEM_PATH_1_0}"
    export XDG_DATA_DIRS="${xdgDataDirs}''${XDG_DATA_DIRS:+:$XDG_DATA_DIRS}"
    export SSL_CERT_FILE="${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
    export CGO_ENABLED=1
  '';
}
