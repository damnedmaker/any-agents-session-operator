# Memory

- 2026-12-26: a prompt claude swallows left the turn open for ever (every later Stop is stale). A typed prompt with no hook and no record after QueuedWait now fails `not_delivered`; the check is skipped behind a queued shell command (claude runs the hook only after it), and a Stop with no marker read yet ends no turn.
