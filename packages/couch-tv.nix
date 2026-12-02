# Couch TV (https://github.com/Seagey/couch-tv): bridge sources plus their Python.
# The bridge entry point is bridge/server.py; it loads bridge/lg.py for "kind": "lg".
{ lib, stdenvNoCC, fetchFromGitHub, python3 }:
let
  python = python3.withPackages (ps: with ps; [
    adb-shell
    aiofiles # adb-shell[async]
    aiohttp
    airtouch5py
    androidtvremote2
    cryptography
    pillow
    rsa
    zeroconf
  ]);
in
stdenvNoCC.mkDerivation (finalAttrs: {
  pname = "couch-tv";
  version = "0.13.19";

  src = fetchFromGitHub {
    owner = "Seagey";
    repo = "couch-tv";
    # Commit behind tag v0.13.19.
    rev = "d6d5b3b186efb7fa3aae0140775763eca021d5b9";
    hash = "sha256-5iW6wzTW5d9b9P2oi9zeYpMolNBtNJkK6vVxqlJ9WOM=";
  };

  postPatch = ''
    ${python.interpreter} ${./patch-couch-tv.py}
  '';

  dontConfigure = true;
  dontBuild = true;
  # Keep the upstream layout: the bridge finds its files relative to the repo root.
  installPhase = ''
    runHook preInstall
    mkdir -p $out/share
    cp -r . $out/share/couch-tv
    runHook postInstall
  '';
  dontFixup = true;

  passthru = { inherit python; };

  meta = {
    description = "Couch TV bridge and LG webOS app sources";
    homepage = "https://github.com/Seagey/couch-tv";
    license = lib.licenses.mit;
  };
})
