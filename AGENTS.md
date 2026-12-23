# Agent Protocol Kit

- **Behavioral contracts.** Define each protocol by what callers request and what APK guarantees. Protocols need not map one-to-one to native features.
- **Harness-specific implementation.** Choose or combine native features and add adapter logic as needed to fulfill the same contract on each harness.
- **Exact harness names.** Never group or mix different harnesses of one provider under a shared name. For example, write "Codex Desktop", not "Codex": APK supports Codex Desktop but not Codex CLI.
- **Support limits.** When direct support is missing, use a fallback if the contract permits it. Tell callers which approach was used and which guarantees remain unavailable.
- **Ownership.** APK owns protocol implementation and compatibility. Consumers own product policy and workflows.

## Compatibility testing

- When adding a protocol, add a test case for each harness.
- When a case passes, update `verified_version` for that protocol and harness to the version tested.

## Examples rejected for crossing responsibility boundaries

- **APK-managed mailbox store (e.g., SQLite):** Storing undeliverable or deferred messages in a separate APK-owned database and tracking pickup, claim, or retry state until a session consumes them.
  - **Why:** Turns a stateless protocol layer into a stateful messaging service. APK submits to a reachable session and reports the harness's receipt; message queuing, pickup state, and retries belong outside APK (**Ownership**).
- **Pi `accepted` gated on the session file:** Requiring Pi's session file to record an injected message before `message.Inject` reports `accepted` (by default or via a Pi-only `session.Connection` option).
  - **Why:** Turns a uniform receipt contract into harness-specific persistence semantics. APK reports what the route observes; disk-level completion criteria belong outside APK (**Behavioral contracts**, **Ownership**).
- **Pi post-restart `Recheck` via session-file lookup:** Scanning Pi's session store or passing an explicit Pi session file path across Go/npm/RPC to recheck messages after Pi exits.
  - **Why:** Adds public API and file-format upkeep for a narrow crash-after-handoff case. Because Pi's receiver extension keeps accepted IDs in memory only, declare that limit in `session/support.tsv` (**Support limits**, **Ownership**).
- **OpenCode `--standalone` plugin receiver:** Shipping an in-process OpenCode plugin receiver with server-instance routing and local DB inbox lookup to reach `--standalone` servers.
  - **Why:** Chases an optional isolated mode when OpenCode's default background service already satisfies `session` and `message` natively. Adapters fill missing native capability for the contract; keep `--standalone` documented as a support limit in `session/support.tsv` (**Harness-specific implementation**, **Support limits**).
- **File installation, updates, and ownership management:** Having `skill`, `hook`, `tool`, or `model` write, merge, upgrade, or remove skills, hook registrations, or harness config files on disk.
  - **Why:** Deployment lifecycle, merge conflict resolution, and user-edit ownership are installer policy. APK returns compiled files, paths, and plans; callers perform filesystem changes (**Ownership**).
- **Auto-granting hook or workspace trust:** Writing trust hashes or approvals into harness configs (e.g., Codex hook hashes in `config.toml`) or using trust-bypass flags so installed hooks run without user approval.
  - **Why:** Removes a security review gate the harness reserves for the user. `hook.Check` reports readiness, blockers, or unknown status; APK never grants or bypasses trust (**Ownership**, **Support limits**).
- **MCP server connection-spec translation and secret injection:** Translating MCP transport/env field names across harness configs or injecting auth credentials (as opposed to MCP tool access paths in `ToolExposure` and server start state).
  - **Why:** MCP itself is already the protocol; renaming config keys is thin boilerplate and credential handling is caller policy (**Behavioral contracts**, **Ownership**).
- **Worker process lifecycle, auth, and busy-run waiting (`CompactNow`):** Having APK launch/stop workers, manage credentials/budgets/retries, wait for active runs to finish, or re-verify harness context-exclusion rules already interpreted by `session.Read`.
  - **Why:** Worker lifecycle and ensuring an idle worker belong to callers; second-guessing harness context rules duplicates `session.Read` and caused false negatives (**Ownership**).
- **Blocking `message.Inject` on `User` vs `Synthetic` kind (`UnsupportedKindError`):** Splitting injected messages by author kind and rejecting surfaces that lack one to "prevent user-message spoofing."
  - **Why:** False security boundary — any caller able to inject already has local access to send either kind, so no trust boundary exists. Refusing instead of flattening across harnesses leaks harness differences back to callers (**Behavioral contracts**, **Harness-specific implementation**).
