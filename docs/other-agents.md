# Plan for other coding agents

Only Claude Code runs today. This is a plan, not a promise: nothing of it is built, and building
the first other agent gets a design of its own.

## Shape

A second wrapper image per agent that serves the [calls of the operator](wrapper.md), so that the
queue, the pods, the history and the sidecar stay. Instead of typing into a terminal, it speaks
the structured interface of its agent.

## Candidates

Read in their repositories on 2026-12-29. Nothing was run, so every line needs a test before it is
built on.

| Agent | Interface | Resume, interrupt | Endpoint | License |
|---|---|---|---|---|
| [Codex CLI](https://github.com/openai/codex) | `codex app-server`, JSON-RPC, also typing into a running turn | `thread/resume`, `turn/interrupt` | own base URL, Responses API only | Apache-2.0 |
| [OpenCode](https://github.com/anomalyco/opencode) | `opencode serve`, HTTP, or ACP | by session id on the same data directory; an interrupt call | own base URL, OpenAI-compatible among others | MIT |
| [Gemini CLI](https://github.com/google-gemini/gemini-cli) | ACP over stdio | `loadSession`, `cancel` | `GOOGLE_GEMINI_BASE_URL` | Apache-2.0 |
| [Antigravity CLI](https://github.com/google-antigravity/antigravity-cli) | ACP, or one turn per input line | `--resume`, ACP `session/cancel` | `GOOGLE_GEMINI_BASE_URL` | no license file found |

Order: Codex CLI first, then OpenCode, although the help of `codex` marks `app-server` as
experimental. The Google agents come last: the README of Gemini CLI
limits it to enterprise and paid API keys, and whether Antigravity CLI may be shipped in an image
is not checked.

## What is missing

- **The wrapper.** Its terminal, turn and transcript handling, settings and hooks are written for
  Claude Code. An adapter maps the other agent to the same calls and events, and says which events
  it cannot give.
- **Resume.** The operator saves and uploads one JSONL transcript. An agent that keeps a database
  or a directory needs its own way to save and restore it.
- **Login.** An `AgentAuth` is a Claude subscription, an Anthropic API key or an endpoint, and its
  egress rule admits `/v1/messages` only. Other agents need their own login kind and paths.
- **Objects.** `claudeSettings` of an `Agent` and the model names mean nothing to another agent.
- **Claude Code features.** Self-commands, compaction nudges, shell commands with `!` and the
  subscription usage of [usage.md](usage.md) are left out of a first version unless the agent has
  its own equivalent.
- **Tests.** A stand-in for the agent, as CI has one for Claude Code, and a check with the real
  program at each version bump.

## Cost

A rough guess, not measured: 1500 to 5300 changed lines for the first agent, with its tests. The
higher figure is the estimate for building Codex without usage limits and some comforts. Codex
speaks its own app-server protocol, so only after a first ACP agent exists may one more ACP agent
cost a third of that one. Each agent also adds version bumps that can break it.
