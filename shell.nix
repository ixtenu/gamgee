{ pkgs ? import <nixpkgs> { } }:

pkgs.mkShell {
  packages = with pkgs; [
    go
    gopls # language server
    plan9port # the reference sam, used as a test oracle
    python3 # so coding agents can write throwaway scripts

    # Build dependencies for Gio, the graphical interface toolkit.
    pkg-config
    wayland
    libxkbcommon
    libx11
    libxcb
    libxcursor
    libxfixes
    libGL
    vulkan-headers

    # Headless Wayland compositor and Xwayland for running the window tests.
    weston
    xwayland

    # desktop-file-validate, which checks the desktop entry.
    desktop-file-utils
  ];

  # Runtime libraries loaded by Gio.
  LD_LIBRARY_PATH = pkgs.lib.makeLibraryPath (with pkgs; [
    libGL
    vulkan-loader
    wayland
    libxkbcommon
  ]);
}
