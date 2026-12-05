{ pkgs ? import <nixpkgs> { } }:

pkgs.mkShell {
  packages = with pkgs; [
    go
    gopls # language server
    plan9port # the reference sam, used as a test oracle
    python3 # so coding agents can write throwaway scripts

    # What Gio, the toolkit of the graphical interface, builds against.
    pkg-config
    wayland
    libxkbcommon
    libx11
    libxcb
    libxcursor
    libxfixes
    libGL
    vulkan-headers

    # The tests run the program under a headless compositor, and under an
    # X server on it.
    weston
    xwayland

    # desktop-file-validate, which checks the desktop entry.
    desktop-file-utils
  ];

  # And what it loads when it runs.
  LD_LIBRARY_PATH = pkgs.lib.makeLibraryPath (with pkgs; [
    libGL
    vulkan-loader
    wayland
    libxkbcommon
  ]);
}
