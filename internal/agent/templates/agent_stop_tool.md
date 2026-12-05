Stop a running subagent started with `agent_dispatch`.

Use it when a subagent is stuck, off task, or no longer needed. A stopped subagent sends no report. Its session is kept, so `agent_send` can resume it later with its work in context.

To redirect a subagent rather than stop it, use `agent_send`.

A subagent in an isolated workspace (`workspace: "isolated"`) is stopped by its label; its worktree is kept with the work so far for the `apply_dispatch` or `dismiss_dispatch` decision, and it cannot be resumed: dispatch a new agent to continue the task.
