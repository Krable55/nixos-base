import subprocess, sys, shutil, hashlib, os
ROOT="/Users/kyle/Desktop/nixos-base/packages/holyarrs-tv-proxy-go"
S="/private/tmp/claude-501/s/532951051646/scratchpad"
E="/Users/kyle/Desktop/nixos-base/.swarm/evidence/T4"
F=ROOT+"/internal/cache/cache.go"
ORIG=open(S+"/cache.go.orig").read()
def sha(p): return hashlib.sha256(open(p,'rb').read()).hexdigest()
def run(names):
    pat="^("+"|".join(names)+")$"
    r=subprocess.run(["go","test","-count=1","-timeout","60s","./internal/cache","-run",pat,"-v"],cwd=ROOT,capture_output=True,text=True)
    out=(r.stdout+r.stderr).splitlines()
    keep=[l for l in out if l.startswith(("--- ","=== RUN","    --- ","FAIL","ok","panic","# "))or l.startswith("    ") and "_test.go" in l]
    return r.returncode,"\n".join(keep[:40])
CASES=[
 ("1-error-path-identity","error path: a replaced call that fails must not delete the newer flight",
  "\t\tif c.flights[f.key] == f {\n\t\t\tdelete(c.flights, f.key)\n\t\t}\n\t\tif verdict == Gone {",
  "\t\tdelete(c.flights, f.key)\n\t\tif verdict == Gone {",
  ["TestOldFlightFinishingDoesNotRemoveTheNewFlight"],["TestOldFlightFailingDoesNotRemoveTheNewFlight"],None),
 ("2a-replaced-call-ignored","settle: a replaced call must not publish (!current)",
  "if !current || c.clock.Mono() > f.deadline {","if c.clock.Mono() > f.deadline {",
  ["TestHungCallTimesOutServesStaleAndIsReplaced"],["TestReplacementAtTheExactDeadlineAndTheReplacedCallIsIgnored"],None),
 ("2b-replace-at-exact-deadline","get: an expired call is replaced at now >= deadline",
  "if f == nil || now >= f.deadline {","if f == nil || now > f.deadline {",
  ["TestHungCallTimesOutServesStaleAndIsReplaced"],["TestReplacementAtTheExactDeadlineAndTheReplacedCallIsIgnored"],None),
 ("3-context-cancelled-at-deadline","fly: the call's context is cancelled at its deadline",
  "\tdefer c.clock.AfterFunc(f.policy.Timeout, f.cancel)()\n","",
  ["TestFlightContextIsCancelledAtTheDeadline"],["TestLoaderSeesCancellationAtTheDeadline"],"\tval, err := safeLoad(it.Load, f.ctx)\n"),
 ("4-recheck-finished-call-wins-deadline-tie","await recheck: a call that finished wins over a deadline that already passed",
  "\tif c.clock.Mono() >= limit {\n\t\tif isDone(f.done) {\n\t\t\treturn waitDone\n\t\t}\n\t\treturn waitTimedOut",
  "\tif c.clock.Mono() >= limit {\n\t\treturn waitTimedOut",
  [],["TestAFinishedCallWinsOverASimultaneousDeadline"],None),
 ("4b-post-select-finished-call-wins-cancellation","await: after select, a finished call wins over a simultaneous cancellation or timer",
  "\tif isDone(f.done) {\n\t\treturn waitDone\n\t}\n\treturn state","\treturn state",
  [],["TestAFinishedCallWinsOverASimultaneousCancellation"],None),
 ("5-timer-registration-gap","await: recheck the clock after registering the timer, so time passing in the gap cannot strand a waiter",
  None,"",
  [],["TestWaiterIsNotStrandedByTimePassingBeforeItsTimerIsRegistered"],"\tvar state waitState\n"),
]
only=sys.argv[1] if len(sys.argv)>1 else None
for tag,what,good,bad,older,newer,anchor in CASES:
    if only and only!=tag: continue
    if good is None:
        i=ORIG.index("\t// Time may have passed since remaining was computed"); j=ORIG.index(anchor)
        good=ORIG[i:j]
    assert ORIG.count(good)==1,(tag,"guard text matches",ORIG.count(good))
    lines=["REPAIR %s: %s"%(tag,what),"mutation removes only this guard in the real package (cache.go); restored below.",""]
    shutil.copy(S+"/cache.go.orig",F)
    open(F,"w").write(ORIG.replace(good,bad))
    lines.append("== RED: guard removed ==")
    if older:
        rc,o=run(older); lines+=["-- older test(s) %s (existing before the late tests): exit=%d"%(older,rc),o,""]
    else:
        lines+=["-- no older test exercised this guard",""]
    rc,o=run(newer); lines+=["-- late test(s) %s: exit=%d"%(newer,rc),o,""]
    red_new=rc
    # fresh implementation of the guard
    cur=open(F).read()
    if bad:
        assert cur.count(bad)==1
        open(F,"w").write(cur.replace(bad,good))
    else:  # the guard was deleted outright: write it back before the call
        assert cur.count(anchor)==1
        open(F,"w").write(cur.replace(anchor,good+anchor))
    lines.append("== GREEN: guard implemented again ==")
    rc,o=run(older+newer); lines+=["-- %s: exit=%d"%(older+newer,rc),o,""]
    lines.append("source identical to pre-repair backup: %s"%(sha(F)==sha(S+"/cache.go.orig")))
    open("%s/red-repair-%s.txt"%(E,tag),"w").write("\n".join(lines)+"\n")
    print(tag,"late-test RED exit",red_new,"green exit",rc,"identical",sha(F)==sha(S+"/cache.go.orig"))
shutil.copy(S+"/cache.go.orig",F)
