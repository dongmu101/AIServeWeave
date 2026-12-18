---
name: verify-code
description: Build, run and test code in the workspace before answering. Use when writing, fixing or reviewing code, or when an answer depends on a calculation or on how code behaves.
---

1. Write the relevant code to files. Reproduce the user's code exactly; do not reconstruct missing parts silently, and say what you had to assume.
2. Reproduce the problem or the expected behavior first, with a small test or a script.
3. Make the change, then run the same check again. Iterate until it passes.
4. Cover edge cases the request implies: empty input, zero values, boundaries and errors.
5. Use the toolchain that fits:
   - Go: `go mod init example` once, then `go vet ./...` and `go test ./...`. Only the standard library is available.
   - Python: `python -m unittest` or a plain script with `assert`.
   - Node.js: `node --test`.
   - C/C++: `gcc`/`g++` with `-Wall -Wextra`, or `make`.
6. If a check cannot run here (third-party dependencies, network, services), say so and give the command the user should run.
