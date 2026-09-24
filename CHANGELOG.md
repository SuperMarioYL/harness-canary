# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-09-24

### Added

- Canary injection round-trip for instruction files: backup, inject, restore — crash-safe and idempotent, with a `--dry-run` plan output that prints detected files and planned canary blocks without touching anything.
- Harness adapters for Claude Code, Codex, and ZCode: headless one-shot probe tasks, transcript parsing (JSONL for Claude Code/Codex, read-only SQLite for ZCode main sessions), and per-file marker-recall verdicts with a first-class binary-absent "not verified" outcome.
- Red/green verdict table for TTY plus `--json` output, zh/en READMEs, demo recording, and launch kit.

[0.1.0]: https://github.com/SuperMarioYL/harness-canary/releases/tag/v0.1.0
