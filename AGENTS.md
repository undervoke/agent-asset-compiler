# Agent Protocol Kit

- **Behavioral contracts.** Define each protocol by what callers request and what APK guarantees. Protocols need not map one-to-one to native features.
- **Harness-specific implementation.** Choose or combine native features and add adapter logic as needed to fulfill the same contract on each harness.
- **Exact harness names.** Never group or mix different harnesses of one provider under a shared name. For example, write "Codex Desktop", not "Codex": APK supports Codex Desktop but not Codex CLI.
- **Support limits.** When direct support is missing, use a fallback if the contract permits it. Tell callers which approach was used and which guarantees remain unavailable.
- **Ownership.** APK owns protocol implementation and compatibility. Consumers own product policy and workflows.

## Compatibility testing

- When adding a protocol, add a test case for each harness.
- When a case passes, update `verified_version` for that protocol and harness to the version tested.
