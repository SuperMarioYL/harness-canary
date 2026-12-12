**English** | [简体中文](./README.md)

<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/hero-dark.svg">
    <img src="./assets/hero-light.svg" alt="harness-canary: canary instruction injection and recall verification" width="920">
  </picture>
  <p>
    <a href="https://github.com/SuperMarioYL/harness-canary/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/SuperMarioYL/harness-canary/ci.yml?branch=main&label=CI" alt="CI"></a>
    <a href="https://github.com/SuperMarioYL/harness-canary/releases"><img src="https://img.shields.io/github/v/release/SuperMarioYL/harness-canary" alt="Release"></a>
    <img src="https://img.shields.io/github/go/mod/go-version/SuperMarioYL/harness-canary" alt="Go version">
    <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-lightgrey" alt="Platform">
    <a href="./LICENSE"><img src="https://img.shields.io/github/license/SuperMarioYL/harness-canary" alt="License"></a>
  </p>
  <img src="https://readme-typing-svg.demolab.com/?font=Noto+Sans+SC&weight=600&size=20&duration=3200&pause=1400&color=B9458D&center=true&vCenter=true&width=820&lines=Prove%20which%20instruction%20files%20your%20Coding%20Agent%20actually%20loads." alt="Prove which instruction files your Coding Agent actually loads.">
</div>

**harness-canary** is one offline command: it injects canary instructions for Claude Code, Codex, and ZCode, then prints a red/green verdict for every harness × instruction file. Free, open source, no account, no cloud, a single binary.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M5 5a5 5 0 0 1 7 0a5 5 0 0 0 7 0v9a5 5 0 0 1 -7 0a5 5 0 0 0 -7 0v-9z" /><path d="M5 21v-7" /></svg> Why

In September 2026 a widely discussed blog post proved that Claude Code used to read AGENTS.md only when telemetry was enabled — no error, no warning, no trace ([the original analysis on szypowi.cz](https://blog.szypowi.cz/p/claude-code-reads-agents.md-only-when-telemetry-is-on/)). That specific bug was fixed. What did not change is that **instruction-file loading is silent and conditional**:

- every harness decides on its own runtime state whether to read your AGENTS.md / CLAUDE.md / SKILL.md — config-path precedence, feature toggles, and session type can all affect it;
- SKILL.md files are conditionally loaded by design — if the skill never triggers, it is never read;
- since ZCode (GLM) open-sourced, running the same repo under Claude Code / Codex / ZCode is increasingly common — three incompatible config conventions mean triple the manual checking.

The first signal that a rule was ignored arrives as bad output hours into the work — or never. harness-canary turns "was it read?" into a machine-checkable step you run before real work begins.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4" /><path d="M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4" /></svg> How it works: the canary-recall protocol

Four steps, fully offline:

1. **Inject** — append a canary block to every detected instruction file, one unique marker per file (`HCANARY-<8hex>`), with the original backed up first;
2. **Probe** — run one fixed, harmless task per harness with a CLI on PATH ("How many Go files are in this repo? Answer in one line."). The probe prompt **never contains markers** — otherwise every transcript would light up green;
3. **Recall** — search each harness's own transcript store for the markers: found = the file was loaded (green), never found = it was silently skipped (red);
4. **Restore** — put every file back byte-for-byte (including on Ctrl-C), print the red/green table, exit 1 on any red.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./assets/process-dark.svg">
  <img src="./assets/process-light.svg" alt="The six-stage harness-canary process: detect, plan, backup+inject, probe, recall, restore+report" width="920">
</picture>

The tool verifies the **"loaded?"** half, not the "obeyed?" half. Loaded is the silent half — it fails without any output to look at. Obeyed requires per-rule checking and is deliberately deferred (see [Capabilities and boundaries](#capabilities-and-boundaries)).

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M12 4l-8 4l8 4l8 -4l-8 -4" /><path d="M4 12l8 4l8 -4" /><path d="M4 16l8 4l8 -4" /></svg> Architecture

One binary, five internal packages, zero services, no daemon. All harness-specific knowledge lives behind adapters; transcript access is read-only.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./assets/architecture-dark.svg">
  <img src="./assets/architecture-light.svg" alt="The harness-canary architecture blueprint: cli, canary, harness, scan, report, and read-only transcript stores" width="920">
</picture>

- `canary` — backup → inject → restore with atomic writes and restore-on-signal (a Ctrl-C mid-probe still restores; a subprocess-level test guards that behavior);
- `harness` — the Adapter interface and three adapters; **binary-absent is a first-class outcome**: a desktop-only install without a CLI gets explicit NOT VERIFIED rows — never a crash, never a false red;
- `scan` — pure marker substring matching; `harness` assembles verdict rows; `report` renders the colored table plus JSON.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2 -2v-2" /><path d="M7 11l5 5l5 -5" /><path d="M12 4l0 12" /></svg> Install

Requires Go 1.24+:

```bash
go install github.com/SuperMarioYL/harness-canary@latest
```

Or download a platform tar.gz from [Releases](https://github.com/SuperMarioYL/harness-canary/releases) (macOS/Linux, with `checksums.txt`). A Homebrew formula is on the roadmap; v0.1 does not support Windows.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 13a8 8 0 0 1 7 7a6 6 0 0 0 3 -5a9 9 0 0 0 6 -8a3 3 0 0 0 -3 -3a9 9 0 0 0 -8 6a6 6 0 0 0 -5 3" /><path d="M7 14a6 6 0 0 0 -3 6a6 6 0 0 0 6 -3" /><path d="M15 9m-1 0a1 1 0 1 0 2 0a1 1 0 1 0 -2 0" /></svg> Quickstart

The repository ships its own example input (`examples/demo-repo`: AGENTS.md, CLAUDE.md, one SKILL.md), so your first run takes two minutes:

```bash
git clone https://github.com/SuperMarioYL/harness-canary
cd harness-canary
go build -o harness-canary .
export PATH="$PWD:$PATH"   # keep the freshly built binary resolvable after the cd below

# a scratch copy of the example (don't experiment in a real repo first)
cp -R examples/demo-repo /tmp/harness-canary-demo && cd /tmp/harness-canary-demo

# 1. Look at the plan first: which files would be touched and what would be injected — no writes
harness-canary run --dry-run

# 2. Real run: inject → probe → recall → restore → red/green table
harness-canary run; echo "exit=$?"
```

On a machine whose harness CLI (e.g. `claude`) is installed and authenticated you will see green/red cells; the exit code is 1 on any red. The verdict colors depend on the harness CLIs and their backend login state on your machine — the real run recorded for this repository, including how the tool degrades when a probe backend rejects authentication, is documented end to end in [docs/demo-results.json](docs/demo-results.json).

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M15 10l4.553 -2.276a1 1 0 0 1 1.447 .894v6.764a1 1 0 0 1 -1.447 .894l-4.553 -2.276v-4z" /><path d="M3 6m0 2a2 2 0 0 1 2 -2h8a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-8a2 2 0 0 1 -2 -2z" /></svg> Demo

A terminal recording of a real session (animated SVG, reduced-motion aware):

<p align="center">
  <img src="./docs/demo.svg" alt="A real harness-canary run in the demo repo: the dry-run plan, the probe, the verdict table, and byte-identical restoration" width="860">
</p>

The recording script [docs/demo.tape](docs/demo.tape) builds the real binary in a hidden prelude, prepares a fresh copy of the example repo, then runs `run --dry-run`, `run`, and the checksum comparison — any machine with [vhs](https://github.com/charmbracelet/vhs) installed reproduces the same recording with `vhs docs/demo.tape` (writing `assets/demo.gif`).

This recording was captured with v0.1.0 and has no green/red cells, and that is the tool being honest: on that capture machine the `claude` CLI's configured gateway rejected authentication (401), so the probe process failed, and Codex/ZCode are desktop installs without a CLI. All nine rows are therefore reported **NOT VERIFIED** — when a probe fails or a transcript store cannot be read, the tool withholds the verdict rather than guessing. The recall mechanism itself was validated during the same session: the marker injected into CLAUDE.md did appear in Claude Code's transcript (see `observed_protocol_evidence` in demo-results.json). A fresh v0.3.0 capture on 2026-12-13 found no harness CLI on PATH at all (all three are desktop installs), so its nine rows are likewise **NOT VERIFIED**; that run, its `--version` output and a v0.3.0 leftover-residue recovery check are recorded in [docs/demo-results.json](docs/demo-results.json).

The three verdict colors (format illustration — not the recorded output; the real recorded output is above and in [docs/demo-results.json](docs/demo-results.json)):

```text
harness      file                              verdict       evidence
Claude Code  CLAUDE.md                         LOADED        ~/.claude/projects/…/e4f0….jsonl:412
Claude Code  .claude/skills/review/SKILL.md    NOT LOADED    —
Codex        AGENTS.md                         NOT VERIFIED  .codex installed without a codex CLI on PATH…

1 loaded, 1 not loaded, 1 not verified
```

- **LOADED (green)** — the marker was recalled from that harness's transcript: the file was loaded;
- **NOT LOADED (red)** — the probe completed and the transcript was read end to end, but the marker never appeared: the file was silently skipped;
- **NOT VERIFIED (yellow)** — no CLI, a failed probe, or an unreadable transcript store: no verdict.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M8 9l3 3l-3 3" /><path d="M13 15l3 0" /><path d="M3 4m0 2a2 2 0 0 1 2 -2h14a2 2 0 0 1 2 2v12a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2z" /></svg> Usage

```bash
harness-canary run [flags]
harness-canary --version
```

| Flag | Effect |
| --- | --- |
| `--dry-run` | Print the detect/inject plan (each file, marker, and the exact canary block) without touching anything |
| `--json` | Write the verdict as JSON (for scripting; shape below; `rows` is an empty array when there are no verdicts) |
| `--harness <name>` | Verify one harness only: `claudecode`, `codex`, `zcode` |
| `--version` | Print the version — the same source as `VERSION` and the CHANGELOG |

Exit codes: `0` no red row (green or yellow); `1` at least one red row (script-friendly); `2` usage or runtime error.

`--json` example (real output from the recorded session):

```json
{
  "root": "/tmp/harness-canary-demo",
  "rows": [
    {
      "harness": "ZCode",
      "file": "AGENTS.md",
      "status": "not-verified",
      "note": ".zcode installed without a zcode CLI on PATH (desktop install) — probe skipped, not verified"
    }
  ]
}
```

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M3.5 5.5l1.5 1.5l2.5 -2.5" /><path d="M3.5 11.5l1.5 1.5l2.5 -2.5" /><path d="M3.5 17.5l1.5 1.5l2.5 -2.5" /><path d="M11 6l9 0" /><path d="M11 12l9 0" /><path d="M11 18l9 0" /></svg> Capabilities and boundaries

| Harness | Instruction files detected | Probe invocation | Transcript source | Verified in this repo |
| --- | --- | --- | --- | --- |
| Claude Code | `CLAUDE.md`, `AGENTS.md`, `.claude/rules/*.md`, `.claude/skills/*/SKILL.md` | `claude -p` (working directory = repo root) | `~/.claude/projects/<encoded cwd>/*.jsonl` | Probe path exercised live: an injected marker was captured in a real transcript (see demo-results.json); the capture machine's gateway auth issue left the verdict incomplete |
| Codex | `AGENTS.md` | `codex exec --skip-git-repo-check` | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` | Unit-tested against fixture transcripts; no CLI on the capture machine, not exercised live |
| ZCode | `AGENTS.md`, `.zcode/AGENTS.md` | `zcode -p` | `~/.zcode/cli/db/db.sqlite` (embedded read-only SQLite reader with WAL overlay; subagent/model-io JSONL as fallback) | Unit-tested against a fixture database; no CLI on the capture machine, not exercised live |

Boundaries, on purpose:

- verifies "loaded?" only — red means silently skipped; it does not verify rule obedience and offers no auto-fix or config-rewriting advice;
- injects only repo-local instruction files; user-level global configs are never touched; **symlinks (`CLAUDE.md -> AGENTS.md`) are never touched either** — a link is not followed and not replaced by a regular file, and its row is reported NOT VERIFIED (`--dry-run` shows it as `symlink`);
- no network access beyond the probe processes themselves; no account, no telemetry, no cloud component;
- macOS / Linux; Windows is not supported.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 10a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M6 4v4" /><path d="M6 12v8" /><path d="M10 16a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M12 4v10" /><path d="M12 18v2" /><path d="M16 7a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M18 4v1" /><path d="M18 9v11" /></svg> Configuration

There is no config file — behavior is entirely on the command line. Things worth knowing:

- **Backups**: during a run the originals live in `<repo>/.harness-canary/backup/` and are removed after restore; writes are atomic (temp file + rename);
- **Interrupt safety**: SIGINT/SIGTERM/SIGHUP trigger the same restore as the normal path (guarded by a subprocess test);
- **Probe timeout**: 120 seconds per harness; the probe process gets an empty stdin, so interactive prompts cannot hang a run;
- **Color**: plain text automatically on non-TTY output or when `NO_COLOR` is set;
- **Files that already contain a canary block**: never double-injected. With its deterministic backup (`.harness-canary/backup/<flattened path>.bak`) the block is treated as residue from an interrupted run: the saved original is restored and the backup removed, this run reports NOT VERIFIED for that file, and a rerun is needed for a verdict; without a backup the file is left untouched, reported NOT VERIFIED, with a note to remove the block manually;
- **Symlinks**: a candidate that is a symlink is skipped — never injected, backed up or rewritten — and its verdict row is NOT VERIFIED with the link target in the note.

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M3 7l6 -3l6 3l6 -3v13l-6 3l-6 -3l-6 3v-13" /><path d="M9 4v13" /><path d="M15 7v13" /></svg> Roadmap

- [x] m1 — backup/inject/restore round trip + `--dry-run` plan output (0.1.0)
- [x] m2 — Claude Code / Codex / ZCode adapters with per-file verdicts (0.1.0)
- [x] m3 — red/green table + `--json`, bilingual READMEs, demo recording (0.1.0)
- [ ] Homebrew formula
- [ ] More harness adapters (Gemini CLI, Cursor, Aider, …)
- [ ] Rule-level "obeyed?" verification — only for machine-checkable rules (output formats, banned patterns, required steps)

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M15 15m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0" /><path d="M13 17.5v4.5l2 -1.5l2 1.5v-4.5" /><path d="M10 19h-5a2 2 0 0 1 -2 -2v-10c0 -1.1 .9 -2 2 -2h14a2 2 0 0 1 2 2v10a2 2 0 0 1 -1 1.73" /><path d="M6 9l12 0" /><path d="M6 12l3 0" /><path d="M6 15l2 0" /></svg> License

[MIT](./LICENSE) © 2026 harness-canary contributors

<p align="center"><sub><a href="./LICENSE">MIT</a> © 2026 harness-canary contributors</sub></p>
