// Command harness-canary is the pre-flight check for coding-agent
// instruction files: it injects a unique canary marker into every detected
// instruction file, runs one headless probe task per installed harness, and
// checks each harness transcript for marker recall — green means the file
// was loaded, red means it was silently skipped.
package main

import "github.com/SuperMarioYL/harness-canary/internal/cli"

func main() {
	cli.Execute()
}
