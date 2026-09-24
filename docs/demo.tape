# Reproducible recording of the 10-minute happy path, time-compressed.
#
# The tape drives the real binary end to end:
#   1. build from the repo root (hidden prelude)
#   2. fresh copy of examples/demo-repo at /tmp/harness-canary-demo
#   3. harness-canary run --dry-run   (the detect/inject plan)
#   4. harness-canary run             (probe + recall + restore + verdict)
#   5. checksums proving byte-identical restoration
#
# Verdict rows reflect the machine running the tape: on a host whose harness
# CLI has working auth you will see green/red cells; where a probe cannot run
# the tool reports NOT VERIFIED (its documented degrade behavior).
Output assets/demo.gif

Set Shell bash
Set FontSize 15
Set Width 1120
Set Height 640
Set Margin 0
Set Padding 28
Set Theme {"background":"#140d19","foreground":"#fdeefd","black":"#140d19","brightBlack":"#7a6681","green":"#4ade80","yellow":"#facc15","red":"#f87171","blue":"#f6acf5","magenta":"#e656af","cyan":"#e76a74","white":"#fdeefd","brightWhite":"#fdeefd"}

Hide
Type "export PS1='$ ' && clear" Enter
Sleep 1s
Type "go build -o /tmp/hc-bin/harness-canary . && rm -rf /tmp/harness-canary-demo && cp -R examples/demo-repo /tmp/harness-canary-demo && export PATH=/tmp/hc-bin:$PATH" Enter
Sleep 15s
Type "cd /tmp/harness-canary-demo" Enter
Sleep 1s
Show

Type@250ms "harness-canary run --dry-run" Enter
Sleep 5s

Hide
Type "harness-canary run" Enter
Sleep 165s
Show
Sleep 4s

Type@250ms "shasum AGENTS.md CLAUDE.md .claude/skills/pr-review-style/SKILL.md" Enter
Sleep 4s
Sleep 3s
