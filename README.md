[English](./README.en.md) | **简体中文**

<div align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./assets/hero-dark.svg">
    <img src="./assets/hero-light.svg" alt="harness-canary：金丝雀指令注入与召回验证" width="920">
  </picture>
  <p>
    <a href="https://github.com/SuperMarioYL/harness-canary/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/SuperMarioYL/harness-canary/ci.yml?branch=main&label=CI" alt="CI"></a>
    <a href="https://github.com/SuperMarioYL/harness-canary/releases"><img src="https://img.shields.io/github/v/release/SuperMarioYL/harness-canary" alt="Release"></a>
    <img src="https://img.shields.io/github/go/mod/go-version/SuperMarioYL/harness-canary" alt="Go version">
    <img src="https://img.shields.io/badge/platform-macOS%20%7C%20Linux-lightgrey" alt="Platform">
    <a href="./LICENSE"><img src="https://img.shields.io/github/license/SuperMarioYL/harness-canary" alt="License"></a>
  </p>
  <img src="https://readme-typing-svg.demolab.com/?font=Noto+Sans+SC&weight=600&size=20&duration=3200&pause=1400&color=B9458D&center=true&vCenter=true&width=820&lines=%E4%BD%A0%E7%9A%84%20Coding%20Agent%20%E7%9C%9F%E7%9A%84%E8%AF%BB%E5%88%B0%E4%BA%86%E4%BD%A0%E7%9A%84%20AGENTS.md%20%E5%90%97%EF%BC%9F" alt="你的 Coding Agent 真的读到了你的 AGENTS.md 吗？">
</div>

**harness-canary** 是一条离线命令：向 Claude Code、Codex、ZCode 注入金丝雀指令，对各 harness × 指令文件给出红/绿判定。免费、开源、无账号、无云端、单二进制。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M5 5a5 5 0 0 1 7 0a5 5 0 0 0 7 0v9a5 5 0 0 1 -7 0a5 5 0 0 0 -7 0v-9z" /><path d="M5 21v-7" /></svg> 为什么

2026 年 9 月，一篇被广泛讨论的博文证实：Claude Code 曾只在遥测开启时读取 AGENTS.md——不报错、不告警、不留任何痕迹（[szypowi.cz 的原始分析](https://blog.szypowi.cz/p/claude-code-reads-agents.md-only-when-telemetry-is-on/)）。那个具体的 bug 修复了，但**「指令文件的加载是静默的、有条件的」**没有变：

- 每个 harness 按自己的运行时状态决定读不读你的 AGENTS.md / CLAUDE.md / SKILL.md（配置路径优先级、功能开关、会话类型都可能影响它）；
- SKILL.md 这类技能文件本来就是按条件加载的——没触发就没读；
- ZCode（GLM）开源后，同一个仓库被 Claude Code / Codex / ZCode 轮着跑越来越常见，三套互不兼容的配置路径，意味着三倍的手工核对。

你写的规则，第一条信号今天要等到坏输出才出现——或者永远不出现。harness-canary 把「读没读到」变成一条机器可判定的检查，在真正开工之前跑完。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M20 11a8.1 8.1 0 0 0 -15.5 -2m-.5 -4v4h4" /><path d="M4 13a8.1 8.1 0 0 0 15.5 2m.5 4v-4h-4" /></svg> 原理：canary-recall 协议

整件事只有四步，全部离线：

1. **注入** —— 给检测到的每份指令文件追加一个金丝雀块，每份文件的 marker 唯一（`HCANARY-<8hex>`），原文件先备份；
2. **探测** —— 对每个装了 CLI 的 harness 跑一个固定的无害任务（"How many Go files are in this repo? Answer in one line."）。探测提示词**永不包含 marker**——否则 transcript 里会全是假绿；
3. **召回** —— 在每个 harness 自己的 transcript 存储里查找 marker：找到 = 文件被加载过（绿），没找到 = 被静默跳过（红）；
4. **还原** —— 所有文件按字节还原（包括 Ctrl-C 中途打断），打印红/绿表，有红则退出码 1。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./assets/process-dark.svg">
  <img src="./assets/process-light.svg" alt="harness-canary 六阶段流程：detect、plan、backup+inject、probe、recall、restore+report" width="920">
</picture>

工具验证的是「**loaded？**」（文件被加载了吗），不是「obeyed？」（规则被遵守了吗）。loaded 是静默失效的那一半——它失败时没有任何输出可看；obeyed 需要逐条规则判定，是刻意留到以后的（见 [能力与边界](#能力与边界)）。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M12 4l-8 4l8 4l8 -4l-8 -4" /><path d="M4 12l8 4l8 -4" /><path d="M4 16l8 4l8 -4" /></svg> 架构

单二进制，五个内部包，零服务，零守护进程。所有 harness 专属知识隔离在适配器里；transcript 访问只读。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./assets/architecture-dark.svg">
  <img src="./assets/architecture-light.svg" alt="harness-canary 架构蓝图：cli、canary、harness、scan、report 与只读 transcript 存储" width="920">
</picture>

- `canary` — 备份 → 注入 → 还原，原子写入，restore-on-signal（Ctrl-C 也还原，有子进程测试守护这个行为）；
- `harness` — Adapter 接口与三个适配器；**「CLI 不在 PATH」是一等公民结果**：桌面版安装（没有 CLI）的 harness 得到显式的 NOT VERIFIED 行，绝不崩溃、绝不假红；
- `scan` — 纯 marker 子串匹配；`harness` — 判定行装配；`report` — 彩色表格 + JSON。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 17v2a2 2 0 0 0 2 2h12a2 2 0 0 0 2 -2v-2" /><path d="M7 11l5 5l5 -5" /><path d="M12 4l0 12" /></svg> 安装

需要 Go 1.24+：

```bash
go install github.com/SuperMarioYL/harness-canary@latest
```

或从 [Releases](https://github.com/SuperMarioYL/harness-canary/releases) 下载对应平台的 tar.gz（macOS/Linux，含 `checksums.txt`）。Homebrew formula 在路线图中；v0.1 不支持 Windows。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 13a8 8 0 0 1 7 7a6 6 0 0 0 3 -5a9 9 0 0 0 6 -8a3 3 0 0 0 -3 -3a9 9 0 0 0 -8 6a6 6 0 0 0 -5 3" /><path d="M7 14a6 6 0 0 0 -3 6a6 6 0 0 0 6 -3" /><path d="M15 9m-1 0a1 1 0 1 0 2 0a1 1 0 1 0 -2 0" /></svg> 快速开始

仓库自带示例输入（`examples/demo-repo`：AGENTS.md、CLAUDE.md、一个 SKILL.md），两分钟跑完第一条命令：

```bash
git clone https://github.com/SuperMarioYL/harness-canary
cd harness-canary
go build -o harness-canary .
export PATH="$PWD:$PATH"   # 让下面 cd 之后仍能直接调用刚构建的二进制

# 干净的示例目录（避免在你的真实仓库里先试手）
cp -R examples/demo-repo /tmp/harness-canary-demo && cd /tmp/harness-canary-demo

# 1. 先看计划：会碰哪些文件、注入什么内容——不碰任何文件
harness-canary run --dry-run

# 2. 真正运行：注入 → 探测 → 召回 → 还原 → 红/绿表
harness-canary run; echo "exit=$?"
```

在装了 harness CLI（如 `claude`）且登录正常的机器上，你会看到绿/红判定；有红行时退出码为 1。判定列的颜色取决于你机器上的 harness CLI 与其后端登录状态——本仓库录制的真实运行（包括探测后端拒绝认证时工具如何降级）完整记录在 [docs/demo-results.json](docs/demo-results.json)。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M15 10l4.553 -2.276a1 1 0 0 1 1.447 .894v6.764a1 1 0 0 1 -1.447 .894l-4.553 -2.276v-4z" /><path d="M3 6m0 2a2 2 0 0 1 2 -2h8a2 2 0 0 1 2 2v8a2 2 0 0 1 -2 2h-8a2 2 0 0 1 -2 -2z" /></svg> 演示

一次真实运行的终端录像（动画 SVG，尊重 reduced-motion）：

<p align="center">
  <img src="./docs/demo.svg" alt="harness-canary 在示例仓库上的真实运行录像：dry-run 计划、探测、判定表与字节级还原" width="860">
</p>

录制脚本 [docs/demo.tape](docs/demo.tape) 会在隐藏的预置步骤里构建真实二进制、准备一份全新的示例仓库，然后依次执行 `run --dry-run`、`run` 和校验和对比——任何装有 [vhs](https://github.com/charmbracelet/vhs) 的机器都能用 `vhs docs/demo.tape` 复现同样的录制（输出 `assets/demo.gif`）。

这段录像采集于 v0.1.0，9 行全部判为 **NOT VERIFIED**，而这正是工具的诚实之处：录制机的 `claude` CLI 所配置的网关拒绝了认证（401），探测进程失败；Codex/ZCode 只有桌面安装、无 CLI。探测失败或存储不可读时，工具宁可不给判定，也绝不报假红或假绿。协议本身的召回机制在同一次会话中得到了验证：注入到 CLAUDE.md 的 marker 确实出现在了 Claude Code 的 transcript 里（见 demo-results.json 中的 `observed_protocol_evidence`）。2026-12-13 又用 0.3.0 重新采集了一次：捕获机上三个 harness 都只有桌面安装、没有 CLI，9 行同样全部是 **NOT VERIFIED**；该次运行、`--version` 输出和 v0.3.0 的中断残留恢复检查都记录在 [docs/demo-results.json](docs/demo-results.json)。

判定表的三种颜色（表格式样示意，非本次录制输出；真实录制输出见上方与 [docs/demo-results.json](docs/demo-results.json)）：

```text
harness      file                              verdict       evidence
Claude Code  CLAUDE.md                         LOADED        ~/.claude/projects/…/e4f0….jsonl:412
Claude Code  .claude/skills/review/SKILL.md    NOT LOADED    —
Codex        AGENTS.md                         NOT VERIFIED  .codex installed without a codex CLI on PATH…

1 loaded, 1 not loaded, 1 not verified
```

- **LOADED（绿）** — marker 在该 harness 的 transcript 中被召回，文件被加载过；
- **NOT LOADED（红）** — 探测正常完成、transcript 完整可读，但 marker 从未出现：文件被静默跳过；
- **NOT VERIFIED（黄）** — 无 CLI、探测失败、或 transcript 存储读不完整：没有判定。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M8 9l3 3l-3 3" /><path d="M13 15l3 0" /><path d="M3 4m0 2a2 2 0 0 1 2 -2h14a2 2 0 0 1 2 2v12a2 2 0 0 1 -2 2h-14a2 2 0 0 1 -2 -2z" /></svg> 使用

```bash
harness-canary run [flags]
harness-canary --version
```

| Flag | 作用 |
| --- | --- |
| `--dry-run` | 只打印检测/注入计划（每份文件、marker、确切的金丝雀块），不碰任何文件 |
| `--json` | 以 JSON 输出判定表（供脚本消费；结构见下；没有判定行时 `rows` 是空数组） |
| `--harness <name>` | 只验证一个 harness：`claudecode`、`codex`、`zcode` |
| `--version` | 打印版本；与 `VERSION`、`CHANGELOG` 同源 |

退出码：`0` 无红行（绿或黄）；`1` 有红行（可直接用于脚本判断）；`2` 用法或运行错误。

`--json` 示例（来自录制会话的真实输出）：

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

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M3.5 5.5l1.5 1.5l2.5 -2.5" /><path d="M3.5 11.5l1.5 1.5l2.5 -2.5" /><path d="M3.5 17.5l1.5 1.5l2.5 -2.5" /><path d="M11 6l9 0" /><path d="M11 12l9 0" /><path d="M11 18l9 0" /></svg> 能力与边界

| Harness | 检测的指令文件 | 探测调用 | Transcript 来源 | 本仓库的验证状态 |
| --- | --- | --- | --- | --- |
| Claude Code | `CLAUDE.md`、`AGENTS.md`、`.claude/rules/*.md`、`.claude/skills/*/SKILL.md` | `claude -p`（工作目录 = 仓库根） | `~/.claude/projects/<cwd 编码>/*.jsonl` | 探测路径已实测：注入的 marker 在真实 transcript 中被捕获（见 demo-results.json）；录制机的网关认证问题使判定未完成 |
| Codex | `AGENTS.md` | `codex exec --skip-git-repo-check` | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` | 单元测试覆盖（fixture transcript）；录制机无 CLI，未实测 |
| ZCode | `AGENTS.md`、`.zcode/AGENTS.md` | `zcode -p` | `~/.zcode/cli/db/db.sqlite`（内嵌只读 SQLite 读取器，含 WAL 覆盖；子代理/model-io JSONL 兜底） | 单元测试覆盖（fixture 数据库）；录制机无 CLI，未实测 |

边界，刻意为之：

- 只验证「loaded？」——红 = 被静默跳过；不验证规则是否被遵守，不给任何自动修复或配置改写建议；
- 只注入仓库本地的指令文件，不动用户级全局配置；**符号链接（如 `CLAUDE.md -> AGENTS.md`）一律不动**：既不顺着链接改到它指向的文件，也不用普通文件顶替链接，该行报 NOT VERIFIED（`--dry-run` 里显示为 `symlink`）；
- 不访问网络（探测进程自身除外），无账号、无遥测、无云端组件；
- macOS / Linux；不支持 Windows。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M4 10a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M6 4v4" /><path d="M6 12v8" /><path d="M10 16a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M12 4v10" /><path d="M12 18v2" /><path d="M16 7a2 2 0 1 0 4 0a2 2 0 0 0 -4 0" /><path d="M18 4v1" /><path d="M18 9v11" /></svg> 配置

没有配置文件，行为全部由命令行决定。几件值得知道的事：

- **备份**：运行期间原文件存放在 `<repo>/.harness-canary/backup/`，还原后自动删除；写入是原子的（临时文件 + rename）；
- **中断安全**：SIGINT/SIGTERM/SIGHUP 会触发与正常路径相同的还原（有子进程级测试守护）；
- **探测超时**：每个 harness 120 秒；探测进程 stdin 为空，交互式提示不会挂住运行；
- **颜色**：非 TTY 输出或设置 `NO_COLOR` 时自动退化为纯文本；
- **已含金丝雀块的文件**：不会重复注入。若同时存在确定性备份（`.harness-canary/backup/<扁平化路径>.bak`），视为上次运行被中断留下的残留：还原备份中的原始内容并删除备份，本次运行对该文件报 NOT VERIFIED，需重跑一次才有判定；若无备份，文件保持原样、报 NOT VERIFIED，并提示手动删除该块；
- **符号链接**：候选文件是符号链接时跳过，不注入、不备份、不改写，判定列报 NOT VERIFIED 并注明链接目标。

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M3 7l6 -3l6 3l6 -3v13l-6 3l-6 -3l-6 3v-13" /><path d="M9 4v13" /><path d="M15 7v13" /></svg> 路线图

- [x] m1 — 备份/注入/还原回路 + `--dry-run` 计划输出（0.1.0）
- [x] m2 — Claude Code / Codex / ZCode 适配器与逐文件判定（0.1.0）
- [x] m3 — 红/绿表 + `--json`、中英双语 README、演示录制（0.1.0）
- [ ] Homebrew formula
- [ ] 更多 harness 适配器（Gemini CLI、Cursor、Aider 等）
- [ ] 规则级「obeyed?」验证——仅限机器可判定的规则（输出格式、禁用模式、必需步骤）

## <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="#B9458D" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" xmlns="http://www.w3.org/2000/svg"><path stroke="none" d="M0 0h24v24H0z" fill="none"/><path d="M15 15m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0" /><path d="M13 17.5v4.5l2 -1.5l2 1.5v-4.5" /><path d="M10 19h-5a2 2 0 0 1 -2 -2v-10c0 -1.1 .9 -2 2 -2h14a2 2 0 0 1 2 2v10a2 2 0 0 1 -1 1.73" /><path d="M6 9l12 0" /><path d="M6 12l3 0" /><path d="M6 15l2 0" /></svg> License

[MIT](./LICENSE) © 2026 harness-canary contributors

<p align="center"><sub><a href="./LICENSE">MIT</a> © 2026 harness-canary contributors</sub></p>
