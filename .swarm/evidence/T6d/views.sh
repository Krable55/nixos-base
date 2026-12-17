. /Users/kyle/Desktop/nixos-base/.swarm/evidence/T6d/env.sh
R=$T6D/raw
(go test -race -count=1 -timeout 2400s -v -skip '^TestDifferentialAgainstPythonTitleAndSeason$' ./internal/views > $R/race-A2-views-skip.txt 2>&1; echo "rc=$? A2-views-race-skip" >> $R/views-driver.txt) &
(go test -count=1 -timeout 1200s -v -run '^TestDifferentialAgainstPythonTitleAndSeason$' ./internal/views > $R/views-title-season-diff-norace.txt 2>&1; echo "rc=$? title-season-diff-norace" >> $R/views-driver.txt) &
wait; echo VDONE >> $R/views-driver.txt
