# Go implementation of the HolyArrs TV proxy: the TV reads, and the TV writes when
# services.holyarrs-tv-proxy.writes.enable is on. Pure Go (CGO_ENABLED=0), static.
# This is the only implementation the module deploys. The Python tree in
# packages/holyarrs-tv-proxy is retained solely as the difftest behavioural oracle and is
# never built or deployed. Nothing here reads the Python tree.
{ lib, stdenv, buildGoModule, file }:
buildGoModule {
  pname = "holyarrs-tv-proxy-go";
  version = "1";

  # Named entries only. difftest (the Python-oracle comparison) needs a host manifest and the
  # Python tree, so it runs outside Nix and never reaches the store.
  src = lib.fileset.toSource {
    root = ./holyarrs-tv-proxy-go;
    fileset = lib.fileset.unions [
      ./holyarrs-tv-proxy-go/go.mod
      ./holyarrs-tv-proxy-go/go.sum
      ./holyarrs-tv-proxy-go/cmd
      ./holyarrs-tv-proxy-go/internal
    ];
  };

  # golang.org/x/text only. Update after any go.mod/go.sum change.
  vendorHash = "sha256-9gTjOPk7+631t3IVuX8HRSDqFwhqoLskv7adxKBIL6Q=";

  env.CGO_ENABLED = "0";
  subPackages = [ "cmd/holyarrs-tv-proxy-go" ];
  ldflags = [ "-s" "-w" ];

  # Every package's tests, not only the CLI's. The views tests are slow on a Pi.
  doCheck = true;
  checkPhase = ''
    runHook preCheck
    export HOME=$TMPDIR
    # The process tests build the CLI with $GOROOT/bin/go; -trimpath leaves runtime.GOROOT() empty.
    export GOROOT=$(go env GOROOT)
    go test -count=1 -timeout 60m ./...
    runHook postCheck
  '';

  doInstallCheck = stdenv.hostPlatform.isLinux;
  nativeInstallCheckInputs = [ file ];
  installCheckPhase = ''
    runHook preInstallCheck
    file -L $out/bin/holyarrs-tv-proxy-go | tee /dev/stderr | grep -q 'statically linked'
    $out/bin/holyarrs-tv-proxy-go --help > /dev/null
    runHook postInstallCheck
  '';

  meta = {
    description = "HolyArrs proxy for the TV (Go)";
    mainProgram = "holyarrs-tv-proxy-go";
    platforms = lib.platforms.unix;
  };
}
