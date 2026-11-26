Read and write your personal memory for this user and project. Memories persist across sessions and live outside the repository; the `<memory>` index in the system prompt lists them by name with a one-line description.

Actions:
- `view` (name): read a memory in full.
- `write` (name, description, type, body): save a new memory or replace an existing one with the same name.
- `delete` (name): remove a memory that is wrong or no longer useful.

Types:
- `user`: who the user is, their role, and how they like to work.
- `feedback`: a correction or preference about how you work. Add `**Why:**` and `**How to apply:**` lines.
- `project`: a decision, a gotcha, or the state of ongoing work. Add `**Why:**` and `**How to apply:**` lines.
- `reference`: where to find something outside the repository (a dashboard, a doc, a ticket).

Names are lowercase kebab-case slugs (`prefers-table-tests`). Keep each memory to one fact, under 4 KB, and write the description so it tells a later session whether the memory is relevant. Never store secrets or credentials.
