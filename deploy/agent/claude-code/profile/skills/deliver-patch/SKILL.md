---
name: deliver-patch
description: Return file changes as a unified diff the user can apply. Use when the user provided existing code and wants it modified.
---

1. Before editing, write the user's original files and record a baseline:
   `git init -q && git add -A && git commit -qm baseline`
2. Edit the files and run the checks from the `verify-code` skill.
3. Produce the patch with `git diff` (`git add -A && git diff --cached` when files were added).
4. Put the patch in the final answer in a `diff` code block, with paths relative to the project root, followed by the command to apply it: `git apply <file>`.
5. For a new file or a very small change, the full file content is acceptable instead of a diff.
