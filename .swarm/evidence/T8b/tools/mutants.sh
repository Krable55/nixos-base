cd "$1" || exit 1
cp internal/text/private.go ../private.orig
run(){ name=$1; expr=$2; perl -0pi -e "$expr" internal/text/private.go
  if cmp -s internal/text/private.go ../private.orig; then echo "$name: MUTATION NOT APPLIED"
  else out=$(go test -count=1 -run 'TestLongToken|TestPrivate' ./internal/text/ 2>&1); r=$(echo "$out" | grep -cE '^\s+(longtoken|private)_test'); echo "$name: $(echo "$out" | tail -1 | cut -c1-40) failing-assertions=$r"; fi
  cp ../private.orig internal/text/private.go; }
run M1-ascii-tail-only-compiles 's/unicode\.IsDigit\(r\)\)/unicode.IsDigit(r) && r < 128)/'
