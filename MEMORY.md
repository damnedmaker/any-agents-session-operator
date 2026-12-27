# Memory

- 2026-12-26: a prompt claude swallows left the turn open for ever (every later Stop is stale). A typed prompt with no hook and no record after QueuedWait now fails `not_delivered`; the check is skipped while queued shell commands are unrecorded (claude runs the hook only after them; counted, and the running shell turn's own record counts none off), and a Stop with no marker read yet ends no turn.
- 2026-12-26: claude holds a typed prompt until all SessionStart hooks are over (a 20s hook delays the prompt hook by 20s) while the session is already ready, so the first prompt after a launch, /clear or /compact has 10 minutes, not QueuedWait.
- 2026-12-27: docs/images comes from the CI artifact `terminal-pictures`, never drawn or edited by hand; scripts/check-pictures.sh takes its list from the `shot` lines of scripts/pictures.sh, so it sits in the `secrets` task, which CI runs also for docs-only changes.
