{ pkgs ? import <nixpkgs> { } }:

pkgs.mkShell {
  packages = with pkgs; [
    go
    gopls # language server
    plan9port # the reference sam, used as a test oracle
    python3 # so coding agents can write throwaway scripts

    # Build dependencies for Gio and FreeType text rendering.
    pkg-config
    freetype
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

    # Converts doc/gamgee.1 to GitHub-readable Markdown (doc/gamgee.1.md).
    pandoc
  ];

  # Runtime libraries loaded by Gio and the GUI.
  LD_LIBRARY_PATH = pkgs.lib.makeLibraryPath (with pkgs; [
    freetype
    libGL
    vulkan-loader
    wayland
    libxkbcommon
  ]);
}
