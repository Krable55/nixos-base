# Swarm worker records — Go TV proxy delivery (T9/T10)

Coordinator: pane `w4:pWA`, label "Coordinator — Go proxy delivery [claude-opus-5]",
cwd /Users/kyle/Desktop/nixos-base. Not registered as a Herdr agent: the Hermes TUI already
occupies the pane, so `agent start` cannot claim it. Supervision uses explicit pane IDs.

Note: `HERDR_ENV` is NOT exported into the coordinator's tool shell, but the pane IS
Herdr-managed. Verified with `herdr pane current --current` returning `pane_id w4:pWA`.
`herdr pane split --current` fails with "requires HERDR_PANE_ID"; pass the explicit pane id
positionally instead (`herdr pane split w4:pWA --direction right`).

Guardrails for this task: max 5 live workers, max 2 levels below coordinator, read-only
workers only until review and diagnosis land.

## T9b review-go-final

- pane: `w4:pWB`  label: "review-go-final [Opus 5.5]"
- agent: review-go-final, kind claude, session 69aeee0f-032c-4e9f-8591-16cffdcc1ac0
- argv: ["claude","--model","claude-opus-5-5"]  (exact Opus 5.5 ID, not the alias)
- parent: coordinator (w4:pWA)
- role: Reviewer, read-only
- task: independent review of the corrected Go candidate (three T8 fixes + integration),
  acceptance R1-R5, including the R5 judgement on 4-spoofed-source slot exhaustion.
- review floor: work model claude-opus-5-5 (T8a/T8b/T8c implementers) | review model
  claude-opus-5-5 | ordering evidence: no higher approved Claude tier exists, so a SEPARATE
  independent reviewer at the same highest tier is used and the exception is disclosed.
  This matches the original T8 review's pattern in this project.
- status: dispatched

## T9c test-live-browse

- pane: `w4:pWC`  label: "test-live-browse [Sonnet 5.5]"
- agent: test-live-browse, kind claude, session 12ea828e-a0a3-4cad-92de-3dcd14d4791d
- argv: ["claude","--model","claude-sonnet-5-5"]  (exact Sonnet 5.5 ID, not the alias)
- parent: coordinator (w4:pWA)
- role: Tester, read-only
- task: diagnose the live `/tv/v2/browse?type=all&cat=a` 404, acceptance R6, classify as
  (a) Go defect, (b) correct given upstream data, or (c) stale test target.
- status: dispatched

## T9d arch-nix-git

- pane: `w4:pWD`  label: "arch-nix-git [Opus 5.5 high]"
- agent: arch-nix-git, kind claude, session e9427a6f-5c33-4469-8ec7-37ae0db820c0
- argv: ["claude","--model","claude-opus-5-5","--effort","high"]  (Architect doing planning,
  so `--effort high` per the skill; exact Opus 5.5 ID, not the alias)
- parent: coordinator (w4:pWA)
- role: Architect (engineering + planning), READ-ONLY
- task: B-5. Nix cannot read the repo's git working-tree status (EDEADLK), blocking all
  evaluation and deployment. Acceptance R7 root cause with proof, R8 least-destructive
  ordered repair plan with a data-preservation step that survives the evicted objects,
  R9b judgement on in-place repair versus a fresh clone outside the iCloud-synced folder.
- why Architect and why read-only: the repo holds three local-only unpushed commits plus the
  whole untracked .swarm evidence tree, so this is data-loss-capable work. The skill requires
  a bounded Architect assessment before affected execution. The worker plans; the coordinator
  executes after review.
- status: dispatched

## Not launched, and why

- Architect: no unresolved design question. The differential and production evidence settled
  the open parity and memory questions without one.
- Python rollback proof: requires a production action on the Pi. Gated on explicit user
  approval; no worker may perform it.
