# 30. File-scoped HCL locals

Date: 2026-12-03

## Status

Accepted

## Decision

Use the bundle definition’s dependency-ordered `locals` evaluator in `defaults.uds.hcl` and `config.uds.hcl`. Each file owns its local names. Only the evaluated variables and settings participate in configuration merging.

This supersedes the variables-only defaults restriction in [ADR-0008](0008-bundle-reconfigure-operation.md). Defaults may declare locals alongside `variables`. File-backed defaults continue to materialize `file()` calls for portable artifacts.

Only bundle definitions receive the built-in `sys.arch` value. A config local may supply `options.architecture`; an explicit CLI override changes the deployment target while the local keeps its file-defined value.
