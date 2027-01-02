# NAL agent instructions

## Task execution approval

Before modifying any files or running any commands, including read-only commands:

1. If requirements are ambiguous or have multiple interpretations, ask clarifying questions with clear options and resolve them with the user.
2. List the files you plan to create or modify, summarize the expected scope of changes, and describe the intended inspection, verification, and operational work.
3. Wait for the user's explicit approval of that scope before making any edits or executing commands.

Approval covers the agreed scope. If the work needs to expand, explain the change and obtain explicit approval before proceeding beyond that scope. Include any planned live deployment and recovery actions in the scope you present for approval.

## Common

- Use a Git worktree for implementation, always placed under `.worktrees/<name>` inside the NAL repository root (e.g., `<nal-root>/.worktrees/<task-name>`, already ignored by `.gitignore`). Never create sibling worktree directories outside the NAL directory (such as `../NAL-<name>`).
- After a PR is merged (or when wrapping up or settling a task after its PR is merged):
  - Remind the user to pull/apply the merged changes on any affected hosts or live services, suggesting the concrete next command or rollout step when applicable.
  - If a session Git worktree, local task branch, or temporary scratch files remain, proactively suggest cleaning up only those session-created artifacts—leaving unrelated uncommitted changes and other worktrees untouched—and wait for confirmation before closing out or settling the session.
- Implement simple, well-defined tasks in the repository when the code is unlikely to need ongoing maintenance. Use external libraries when they improve maintainability, readability, or reliability.
- Follow current syntax, supported APIs, and established patterns for the project's toolchain.
- Do not read `.env` files or similar files that contain secrets or sensitive information. Use documented, non-secret examples and fixtures.
- Agent tool boundaries enforce this repo's policy through `scripts/agent-guard`: secret files are denied and live-infrastructure commands need explicit approval. Per-client setup is in [agent/boundaries.md](agent/boundaries.md).
- Live service changes follow the deploy → health check → rollback runbooks in [agent/rollouts.md](agent/rollouts.md).

## Web

- Use Yarn as the package manager for web projects. Pin the Node.js version in `.tool-versions`.
- Use TypeScript and React. Keep the existing framework for each project and choose Vite or Next.js as appropriate for new projects.
- Configure a linter and formatter. Follow established web practices, including accessible interfaces, responsive layouts, and checking types, tests, and builds before completion.

## Security

- Route all inbound traffic from external networks through Cloudflare Tunnel.
- Open only the ports each node needs.
- Avoid editing Nginx endpoint configuration by hand. Use version-controlled configuration or the established automation.

## Commit messages

Before creating a commit, show the full proposed commit message to the user and wait for approval.

Keep commits GPG-signed; do not pass `--no-gpg-sign` unless the user explicitly approves it. For non-interactive agent commits on Axis (where the default key requires interactive pinentry), sign with `-S776BA4A8CD5676300006A75CD19751712E1C0377`. On hosts where that key is unavailable, ask the user before falling back.

From the root of each worktree, use the Node.js version in `.tool-versions` and run `yarn install --frozen-lockfile` to install the local Husky `commit-msg` hook.

Use scoped Conventional Commits in the form `type(scope): subject`. Use lowercase scopes such as `llm/gateway` and mark breaking changes with a `!` before the colon or a `BREAKING CHANGE` footer. Generated merge and revert messages must also follow the convention when included in a PR. The Commitlint check validates all PR commits and the PR title when GitHub uses it as the default squash subject.

## Tool releases

A tool release runs tests, builds artifacts, and installs the built wheel in an isolated environment before publishing. The tag must match the packaged version, such as `atlas-llm-mcp-v0.2.0` for `version = "0.2.0"` in `pyproject.toml`. A manual release dispatch binds an existing tag to its own commit and creates a new tag at the dispatched `main` commit only after all gates pass.

## Offline verification

- Run `scripts/verify --list` to see the affected components, selected files, and planned component checks without running anything.
- Run `scripts/verify` for affected shell, YAML, and component checks, or `scripts/verify --all` to check everything eligible. Use `--check shell|yaml|yarn|go|python` to run one check class. Affected mode includes branch changes since the merge base with `origin/main` when available, as well as staged, unstaged, and untracked changes. Use `--base <ref>` to compare with a different branch.
- Component checks run each package's own scripts: `web`, the Security Hub frontend and Go daemon (the Go build embeds the frontend bundle), Server Monitor, the LLM gateway and its frontend, and the Atlas MCP tool's unittest suite. Use `--component <name>` (repeatable) to limit component checks to specific packages; file checks are unaffected. A package is blocked when its toolchain is missing or its Node.js major version does not match the nearest `.tool-versions`.
- The verifier needs Git and Python 3.10 or later. YAML checks need PyYAML and shell checks need the script's interpreter and ShellCheck where supported. Component checks need Yarn and the Node.js version the package pins, Go, or Python with the tool's `requirements-test.txt` installed. Exit status `1` means a check failed and `2` means a prerequisite or Git comparison blocked verification. Builds and suites for components not yet listed here use the component's existing workflow.
