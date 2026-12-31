---
name: atlas-llm
description: >-
  Offload a coding, refactoring, test-writing, review, or research task to a
  local LLM hosted on Atlas via the `atlas-llm` MCP server. Use when the user
  invokes `/atlas-llm` or asks to delegate work to Atlas LLM / Qwen.
---

# Offload Task to Atlas LLM (`/atlas-llm`)

Delegate the user's requested task to a local model on Atlas via the connected `atlas-llm` MCP server, then review and report the result.

## Procedure

1. **Determine the task & model**:
   - Use the user's request following `/atlas-llm` as the task prompt. If no task was specified, ask the user what they want to offload.
   - If you don't know which models are authorized for the user's key in this session, call `list_models` on the `atlas-llm` MCP server first.
   - If the user did not specify a model, use the returned `default_model` if it is in `models`, otherwise pick the first model listed in `models` (e.g., `Qwen 3.8 Flash Next (4Bit)`).

2. **Choose the right `atlas-llm` MCP tool**:
   - **Workspace edits or PDF tasks**: Call `run_agent_task` with:
     - `task`: clear, self-contained instructions including relevant file paths and acceptance criteria.
     - `workspace`: the absolute path to the current workspace root.
     - `model`: selected Atlas model.
     - `images`: optional list of local image paths, `data:` URIs, or HTTP(S) image URLs for visual context (the agent can also call `view_image` for workspace images).
     - `allow_shell`: `false` by default; set to `true` only if the user explicitly asked Atlas LLM to run commands/tests.
     - For PDF tasks, include the PDF path relative to `workspace` and ask Atlas to use `convert_pdf`.
   - **Remote stateless edits (when only `agent_task` is available)**:
     - Read only the specific files relevant to the task and pass them in `files={relative_path: content}` to `agent_task`.
     - Inspect the returned `diffs` / `updated_files` and apply approved changes to the workspace.
   - **Pure Q&A, review, summarization, or brainstorming (no file edits needed)**:
     - Call `chat_completion` (passing optional `images=[...]` for screenshots/diagrams) or `multi_turn_chat` (supports OpenAI multimodal `content` arrays with `image_url`, including local file paths).

3. **Verify and summarize**:
   - After Atlas LLM finishes, review any modified files (or diffs) for correctness.
   - If code was modified and tests exist, run a quick verification or report what needs verification.
   - Present a concise summary to the user including:
     - Which Atlas model ran the task
     - Files created/modified (if any)
     - Key results and token usage reported by `atlas-llm`
