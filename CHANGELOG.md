# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.3.0] - 2026-12-12

### Fixed

- Closing the terminal no longer bypasses the crash-safe restore path: `SIGHUP` is part of the default signal set alongside `SIGINT` and `SIGTERM`, so the original files are put back byte-for-byte and the backup directory is removed just as with Ctrl-C.
- Restore is now armed before the inject loop starts, and each file's backup is registered on the session before its first write. A `SIGINT`/`SIGTERM` that lands while later files are still being injected restores every file already modified instead of terminating with canary blocks and backups left behind.
- A canary block left behind by an uncatchable interrupt (`SIGKILL`) is no longer mistaken for a successful present file. When the deterministic backup is still on disk, the next run restores the saved original, removes the backup, and reports the file `NOT VERIFIED` with a rerun needed for a verdict; a block with no backup is left untouched and reported `NOT VERIFIED` with a note to remove it manually.
- An instruction file reached through an intermediate symlink that resolves outside the repository is refused and reported `NOT VERIFIED`, so a repo-local-looking path cannot write to a shared or user-level directory outside the repository root.
- A transcript store that cannot be read end to end no longer produces a trusted `NOT LOADED`: any per-file scan error clears completeness, keeps the read-error note, and reports the harness `NOT VERIFIED`. The ZCode JSONL fallback distinguishes an absent fallback source (benign) from an unreadable one, so a readable sibling cannot mask a read error.
- A probe can no longer outlive its timeout because a descendant inherited stdout/stderr: a 5 s `WaitDelay` bounds the wait, and an expired context or abandoned output pipes map to the existing "probe timed out" error instead of returning a nil success.

## [0.2.0] - 2026-11-05

### Fixed

- A symlinked instruction file (`CLAUDE.md` → `AGENTS.md`) is no longer replaced by a regular copy during a run. Links are left untouched and reported as `NOT VERIFIED`, so a run can neither write to the global config a link resolves to nor change the repository's file type; `--dry-run` prints the decision as a `symlink` line.
- `--json` always emits `rows` as an array. A run that assembled no verdicts used to emit `"rows": null`, which broke `jq '.rows[]'` in a repository with no instruction files yet.

### Added

- `--version`, backed by a single `Version` constant, plus a lockstep test asserting that constant, `VERSION`, and the newest CHANGELOG entry agree — so no version surface can drift unnoticed.

## [0.1.0] - 2026-09-24

### Added

- Canary injection round-trip for instruction files: backup, inject, restore — crash-safe and idempotent, with a `--dry-run` plan output that prints detected files and planned canary blocks without touching anything.
- Harness adapters for Claude Code, Codex, and ZCode: headless one-shot probe tasks, transcript parsing (JSONL for Claude Code/Codex, read-only SQLite for ZCode main sessions), and per-file marker-recall verdicts with a first-class binary-absent "not verified" outcome.
- Red/green verdict table for TTY plus `--json` output, zh/en READMEs, demo recording, and launch kit.

[0.3.0]: https://github.com/SuperMarioYL/harness-canary/releases/tag/v0.3.0
[0.2.0]: https://github.com/SuperMarioYL/harness-canary/releases/tag/v0.2.0
[0.1.0]: https://github.com/SuperMarioYL/harness-canary/releases/tag/v0.1.0
