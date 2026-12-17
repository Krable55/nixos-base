#!/usr/bin/env bash
# T8c mutants of internal/server/limit.go, applied to a scratch copy of the module; each must
# make the focused cap tests fail. Writes raw/mutants.txt. Never edits the tree.
set -u
here=$(cd "$(dirname "$0")" && pwd); src=$here/../../../packages/holyarrs-tv-proxy-go
S=$(mktemp -d); trap 'rm -rf "$S"' EXIT
out=$here/raw/mutants.txt; : > "$out"
mut() { name=$1 old=$2 new=$3
  rm -rf "$S/m"; cp -R "$src" "$S/m"
  python3 -I - "$S/m/internal/server/limit.go" "$old" "$new" <<'PY' || { echo "APPLY-FAILED $name" >> "$out"; return; }
import sys; p,o,n=sys.argv[1:]; s=open(p).read(); assert s.count(o)==1, o; open(p,'w').write(s.replace(o,n))
PY
  if (cd "$S/m" && go test -count=1 -timeout 90s -run 'PerSourceCap|ConnectionCap' ./internal/server/ > "$S/log" 2>&1); then
    echo "SURVIVED $name" >> "$out"
  else echo "KILLED   $name  ($(grep -m1 -E '^\s+\w+_test.go:[0-9]+' "$S/log" | sed 's/^\s*//'))" >> "$out"; fi
}
mut cap64        'const perSourceConns = 16' 'const perSourceConns = 64'
mut cap17        'const perSourceConns = 16' 'const perSourceConns = 17'
mut no-delete    'delete(l.sources, src)' '_ = src'
mut no-unmap     'ip.Unmap().WithZone("")' 'ip.WithZone("")'
mut keep-zone    'ip.Unmap().WithZone("")' 'ip.Unmap()'
mut no-leave     'release: func() { l.leave(src); <-l.sem }' 'release: func() { <-l.sem }'
mut reject-returns-err '		_ = c.Close()
	}' '		_ = c.Close()
		<-l.sem
		return nil, net.ErrClosed
	}'
mut admit-gt     'if l.sources[src] >= l.perSource {' 'if l.sources[src] > l.perSource {'
mut err-keeps-slot '		if err != nil {
			<-l.sem
			return nil, err' '		if err != nil {
			return nil, err'
mut no-source-key 'src, ok := sourceOf(c.RemoteAddr())' 'src, ok := sourceOf(c.RemoteAddr()); ok = false'
echo DONE >> "$out"
