#!/usr/bin/env python3
"""Where Claude Code sessions spend tokens. Reads transcripts read-only; prints names, counts and sizes, never content."""
import argparse
import collections
import datetime
import glob
import json
import os
import re

PROGRAMS = set("awk bash cargo cat chmod claude cp curl cut date df diff docker du echo env file find gh git gitleaks go grep head "
               "helm helmfile jq kill kubectl kustomize ls make mise mkdir mv node npm npx pip pre-commit printf ps pytest python "
               "python3 rg rm ruff sed seq sh shellcheck sleep sort stat tail tar tee terraform test touch tr uniq uv wc which xargs yq".split())
SUBCOMMANDS = {program: set(words.split()) for program, words in {
    "git": "add apply blame branch checkout cherry-pick clean clone commit config diff fetch grep init log ls-files ls-remote merge "
           "merge-base pull push rebase remote reset restore rev-list rev-parse revert rm show stash status switch tag worktree",
    "gh": "api auth issue pr release repo run search workflow", "kubectl": "api-resources delete describe explain get logs top version",
    "docker": "build compose cp images inspect logs ps pull run system", "helm": "dependency lint pull repo show template",
    "helmfile": "apply build diff lint list sync template", "mise": "exec install ls run trust use x",
    "go": "build generate get install list mod run test vet version"}.items()}
METHOD = """Method: weighted = tokens x price relative to input: output 5, cache write 1.25 (5m) or 2 (1h), cache read 0.1
(Opus/Sonnet 5.5 and 5.6 0.05, Fable 5.1/5.2 0.025). "Measured" is the recorded usage. The tables below it are estimates
(4 characters a token, an image 1600): a block costs one cache write at the next request and a cache read at each later
request of its conversation until compaction; tool arguments also cost output. "not attributed" is measured minus the
Sources: assistant text and thinking, loaded deferred tool definitions, and the error of the estimate (4 characters a
token underestimates; a rewrite of the cache is priced as a read). Weighted tokens are relative to each model's own
input price, so totals mix units. A "*" table splits tokens of another table a second way."""


def read_ratio(model):
    return 0.05 if re.match(r"claude-(opus|sonnet)-5-[56]", model) else 0.025 if re.match(r"claude-(fable|mythos)-5-[12]", model) else 0.1


def safe(name, pattern=r"[A-Za-z_][A-Za-z0-9_:.-]{0,99}"):
    return name if isinstance(name, str) and re.fullmatch(pattern, name) else "other"


def server_of(tool):
    return safe(tool.split("__")[1]) if tool.startswith("mcp__") and tool.count("__") >= 2 else "built-in"


def bash_name(command):
    """Program, and subcommand from the allow list, of the first command that does more than set the scene."""
    command = re.sub(r"(?m)^\s*#.*$", "", str(command))  # comments, then quoted text: neither starts a command
    command = re.sub(r"'[^']*'|\"(\\.|[^\"\\])*\"", "_", command)
    lead = None  # named only when nothing follows it
    for segment in re.split(r"[;|\n&]+", command):
        words = segment.split()
        while words and re.match(r"(\w+=|(\d+[smh]?|-.*|timeout|nohup|time|env|sudo|exec|if|while|until|then|do|!|\(|\{)$)", words[0]):
            words.pop(0)
        if not words or words[0] in ("cd", "export", "set", "source", ".", "for", "done", "fi") or words[0].startswith("#"):
            continue
        if words[0] in ("mkdir", "echo", "printf", "sleep"):
            lead = lead or words[0]
            continue
        program = words[0] if words[0] in PROGRAMS else "other"
        rest = iter(words[1:])
        for word in rest if program in SUBCOMMANDS else ():
            if word in ("-C", "-c", "-n", "--namespace", "--context", "-R", "--repo", "-f", "--file", "-l"):
                next(rest, None)  # the flag's value
            elif not word.startswith("-"):
                return f"{program} {word if word in SUBCOMMANDS[program] else 'other'}"
        return program
    return lead or "other"


def size(content):
    """Characters of a string or a list of content blocks."""
    if isinstance(content, str):
        return len(content)
    return sum(6400 if b.get("type") == "image" else len(b.get("text", "")) for b in content or [] if isinstance(b, dict))


class Report:
    def __init__(self):
        self.tables = collections.defaultdict(lambda: collections.defaultdict(collections.Counter))
        self.usage = {}  # message id -> ((group, model), highest counts seen)
        self.first = []  # ((group, model), tokens of the first request)
        self.seen = set()
        self.tools = {}  # tool_use id -> rows of its result
        self.skills = {}  # tool_use id -> skill asked for, counted when its result is not an error

    def new(self, key):
        fresh = key not in self.seen
        self.seen.add(key)
        return fresh

    def add(self, rows, **counts):
        for table, row in rows:
            self.tables[table][row].update(counts)


class Conversation:
    """One transcript. Items are [table rows, characters, price per token so far]."""

    def __init__(self, report, group):
        self.report, self.group = report, group
        self.pending, self.carried, self.prefix = [], [], {}  # prefix: system prompt and tool definitions
        self.reads, self.write, self.first, self.old = 0.0, None, None, False

    def item(self, rows, chars, price=0.0, column="chars"):
        self.report.add(rows, **{column: chars})
        if rows[0][0] == "Sources":
            self.report.add(rows[:1], n=1)
        self.pending.append([rows, chars, price])

    def settle(self):
        """End of a segment: what was sent has also paid the reads of the later requests."""
        sent = [(rows, chars, price + self.reads) for rows, chars, price in self.carried]
        if self.write:
            write, first_read = self.write
            sent += [([("Sources", name)], chars, write + self.reads - first_read) for name, chars in self.prefix.items()]
        for rows, chars, price in sent + [entry for entry in self.pending if entry[2]]:
            self.report.add(rows, weighted=chars / 4 * price)
        self.pending, self.carried, self.reads, self.write = [], [], 0.0, None

    def close(self):
        self.settle()
        for name, chars in self.prefix.items():
            self.report.add([("Sources", name)], n=1, chars=chars)
        if self.first:
            self.report.first.append(self.first)

    def assistant(self, message):
        mid, usage = message.get("id"), message.get("usage")
        if not usage or message.get("model") == "<synthetic>":
            return
        creation = usage.get("cache_creation") or {}
        long = creation.get("ephemeral_1h_input_tokens", 0)
        short = creation.get("ephemeral_5m_input_tokens", 0) if creation else usage.get("cache_creation_input_tokens", 0)
        counts = {"input": usage.get("input_tokens", 0), "output": usage.get("output_tokens", 0),
                  "write_5m": short, "write_1h": long, "read": usage.get("cache_read_input_tokens", 0)}
        if mid in self.report.usage:
            highest = self.report.usage[mid][1]
            highest.update({k: max(v, highest[k]) for k, v in counts.items()})
        else:
            key = (self.group, safe(message.get("model")))
            self.report.usage[mid] = (key, counts)
            ratio, write = read_ratio(key[1]), (short * 1.25 + long * 2) / (short + long) if short + long else 1.25
            if not self.first and not self.old:
                self.first = (key, counts["input"] + short + long + counts["read"])
            self.write = self.write or (write, ratio)
            self.reads += ratio
            self.carried += [[rows, chars, price + write - self.reads] for rows, chars, price in self.pending]
            self.pending = []
        for block in message.get("content") or []:
            if block.get("type") == "tool_use" and self.report.new(block.get("id")):
                self.tool_use(block)

    def tool_use(self, block):
        name, args = safe(block.get("name")), block.get("input") if isinstance(block.get("input"), dict) else {}
        rows = [("Tools", name)]
        if name.startswith("mcp__"):
            rows.append(("MCP servers", server_of(name)))
        if name == "Bash":
            rows.append(("Bash by program*", bash_name(args.get("command", ""))))
        skill = args.get("skill") if name == "Skill" else args.get("name") if name.endswith("__skill_get") else None
        if skill:
            self.report.skills[block.get("id")] = safe(skill, r"[a-z][a-z0-9]{0,20}([-_:][a-z0-9]{1,20}){0,6}")
        self.report.tools[block.get("id")] = rows
        self.report.add(rows, n=1)
        self.item([("Sources", "tool arguments"), *rows], len(json.dumps(args)), 5.0, "arguments")

    def user(self, record, message):
        content = message.get("content")
        skill = [row for row in self.report.tools.get(record.get("sourceToolUseID"), []) if row[0] == "Skills*"]
        if isinstance(content, str) or record.get("isMeta") or record.get("isCompactSummary"):
            if self.report.new(record.get("uuid")):
                name = ("skill text" if skill else "compact summary" if record.get("isCompactSummary")
                        else "meta message" if record.get("isMeta") else "prompt")
                self.item([("Sources", name), *skill], size(content))
            return
        for number, block in enumerate(content or []):
            if block.get("type") == "tool_result" and self.report.new("result:" + str(block.get("tool_use_id"))):
                rows = self.report.tools.get(block.get("tool_use_id"), [("Tools", "other")])
                name = self.report.skills.pop(block.get("tool_use_id"), None)
                if name and not block.get("is_error"):
                    rows.append(("Skills*", name))  # the text of a Skill call follows and finds this row
                    self.report.add(rows[-1:], n=1)
                self.item([("Sources", "tool results"), *rows], size(block.get("content")))
            elif block.get("type") == "text" and self.report.new((record.get("uuid"), number)):
                self.item([("Sources", "prompt")], len(block.get("text", "")))

    def attachment(self, record):
        data = record.get("attachment") or {}
        kind = safe(data.get("type"))
        if kind == "prompt_snapshot":  # repeats, and only some hold the tools: keep the largest
            parts = collections.Counter({"system prompt": sum(map(len, data.get("systemPrompt") or []))})
            for tool in data.get("tools") or []:
                chars = len(tool.get("description", "")) + len(json.dumps(tool.get("schema")))
                parts["tool definitions " + server_of(safe(tool.get("name")))] += chars
            self.prefix.update({name: max(chars, self.prefix.get(name, 0)) for name, chars in parts.items()})
        elif "rendered" in record and self.report.new(record.get("uuid")):
            chars = sum(size(m.get("content")) for m in record["rendered"])
            if kind == "mcp_instructions_delta":
                for name, block in zip(data.get("addedNames", []), data.get("addedBlocks", [])):
                    self.item([("Sources", "MCP instructions"), ("MCP instruction blocks*", safe(name))], len(block))
                    self.report.add([("MCP instruction blocks*", safe(name))], n=1)
                    chars -= len(block)
            self.item([("Sources", kind)], max(chars, 0))


def read(report, path, since):
    group = "main"
    if "/subagents/" in path:
        try:
            with open(path.removesuffix(".jsonl") + ".meta.json") as meta:
                group = safe(json.load(meta).get("agentType"))
        except (OSError, ValueError):
            group = "other"
    conversation = Conversation(report, group)
    with open(path, errors="replace") as lines:
        for line in lines:
            try:
                record = json.loads(line)
            except ValueError:
                continue
            kind, message = record.get("type"), record.get("message") or {}
            if kind not in ("assistant", "user", "attachment", "system"):
                continue
            if record.get("timestamp", since) < since:
                conversation.old = True
            elif kind == "assistant":
                conversation.assistant(message)
            elif kind == "user":
                conversation.user(record, message)
            elif kind == "attachment":
                conversation.attachment(record)
            elif record.get("subtype") == "compact_boundary":
                conversation.settle()
    conversation.close()


def render(report):
    measured = collections.defaultdict(collections.Counter)
    for (group, model), counts in report.usage.values():
        weighted = (counts["input"] + 5 * counts["output"] + 1.25 * counts["write_5m"] + 2 * counts["write_1h"]
                    + read_ratio(model) * counts["read"])
        for key in ((group, model), ("total", "all")):
            measured[key].update(counts, requests=1, weighted=weighted)
    columns = ["requests", "input", "output", "write_5m", "write_1h", "read", "weighted"]
    print("\n## Measured, by session part and model\n" + " | ".join(["group", "model", *columns]))
    for key, row in sorted(measured.items(), key=lambda kv: -kv[1]["weighted"]):
        print(" | ".join([*key, *(str(round(row[c])) for c in columns)]))
    for title, rows in report.tables.items():
        print(f"\n## {title}\nname | count | argument characters | other characters | weighted")
        for name, row in sorted(rows.items(), key=lambda kv: -kv[1]["weighted"])[:25]:
            print(f"{name} | {row['n']} | {row['arguments']} | {row['chars']} | {round(row['weighted'])}")
        if title == "Sources":
            rest = measured[("total", "all")]["weighted"] - sum(row["weighted"] for row in rows.values())
            print(f"not attributed | - | - | - | {round(rest)}")
    groups = collections.defaultdict(list)
    for key, tokens in report.first:
        groups[key].append(tokens)
    print("\n## First request of a conversation, tokens\ngroup | model | conversations | median | max")
    for key, found in sorted(groups.items(), key=lambda kv: -len(kv[1])):
        print(" | ".join([*key, str(len(found)), str(sorted(found)[len(found) // 2]), str(max(found))]))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", default=os.path.expanduser("~/.claude/projects"))
    parser.add_argument("--days", type=float, default=7)
    args = parser.parse_args(argv)
    since = (datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(days=args.days)).strftime("%Y-%m-%dT%H:%M:%S")
    paths = glob.glob(os.path.join(args.root, "**", "*.jsonl"), recursive=True)
    report = Report()
    for path in sorted(paths, key=lambda p: ("/subagents/" in p, p)):  # a record in both counts for the main session
        read(report, path, since)
    agent = safe(os.environ.get("SESSION", "unknown").rsplit("-", 1)[0])
    print(f"# Token usage of agent {agent}, last {args.days:g} days, {len(paths)} transcript files\n{METHOD}")
    render(report)


if __name__ == "__main__":
    main()
