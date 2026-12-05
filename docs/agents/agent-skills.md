# Agent skill rules

- Before adding a user or project skill, inspect the current configuration and
  ownership: `ai.skills` in `datamitsu.config.*` and the skill directories that
  already exist. Generated files under `.datamitsu/` are not writable, and a
  path Datamitsu provisions is never replaced.
- Where the project already uses skill directories, the canonical skill is
  `.agents/skills/<name>/SKILL.md`, with its companion files in that directory.
  An existing supported harness directory that needs it elsewhere, such as
  `.claude/skills/`, gets a relative directory symlink
  (`.claude/skills/<name>` -> `../../.agents/skills/<name>`). Never duplicate
  the files or create a harness directory the project does not use.
- If the user wants the skill managed, offer Datamitsu's `ai.skills`
  configuration instead.
