# agent-asset-compiler

A build-time compiler for turning shared asset definitions into native formats for different coding agents.

The first goal is to write a skill once and resolve tool names for each agent. For example, a skill that asks the user a question would use `AskUserQuestion` in Claude Code and `question` in OpenCode.

Each project owns the installation, versioning, and removal of its generated assets.

Built for personal use. Licensed under the [MIT License](LICENSE).
