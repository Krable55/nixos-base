. /Users/kyle/Desktop/nixos-base/.swarm/evidence/T6d/env.sh
R=$T6D/raw; : > $R/fuzz-summary.txt
grep -rn "^func Fuzz" --include='*_test.go' . | sed 's/^\.\/\([^:]*\)\/[^/:]*:[0-9]*:func \(Fuzz[A-Za-z0-9_]*\)(.*/\1 \2/' | LC_ALL=C sort > $R/fuzz-targets.txt
while read pkg tgt; do
  go test -run '^$' -fuzz "^${tgt}\$" -fuzztime 20s -parallel 4 ./$pkg > $R/fuzz-$tgt.txt 2>&1; rc=$?
  echo "rc=$rc $pkg $tgt $(grep -o 'execs: [0-9]*' $R/fuzz-$tgt.txt | tail -1)" >> $R/fuzz-summary.txt
done < $R/fuzz-targets.txt
echo FUZZDONE >> $R/fuzz-summary.txt
