{ pkgs ? import <nixpkgs> { } }:

pkgs.mkShell {
  packages = with pkgs; [
    go
    plan9port # the reference sam, used as a test oracle
  ];
}
