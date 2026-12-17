# Read-only LAN proxy between HolyArrs and the TV. Python standard library only.
{ lib, stdenvNoCC, python3 }:
stdenvNoCC.mkDerivation {
  pname = "holyarrs-tv-proxy";
  version = "1";

  # Named files only: nothing else in the directory can reach the store.
  src = lib.fileset.toSource {
    root = ./holyarrs-tv-proxy;
    fileset = lib.fileset.unions [
      ./holyarrs-tv-proxy/downloads.py
      ./holyarrs-tv-proxy/explore.py
      ./holyarrs-tv-proxy/hls.py
      ./holyarrs-tv-proxy/media.py
      ./holyarrs-tv-proxy/newpop.py
      ./holyarrs-tv-proxy/proxy.py
      ./holyarrs-tv-proxy/search.py
      ./holyarrs-tv-proxy/serve.py
      ./holyarrs-tv-proxy/title.py
    ];
  };

  dontConfigure = true;
  dontBuild = true;
  installPhase = ''
    runHook preInstall
    install -Dm444 -t $out/share/holyarrs-tv-proxy downloads.py explore.py hls.py media.py newpop.py proxy.py search.py serve.py title.py
    runHook postInstall
  '';
  dontFixup = true;

  passthru.python = python3;

  meta.description = "Read-only HolyArrs proxy for the TV";
}
