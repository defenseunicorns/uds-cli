# Dependency stubs

The root [`go.mod`](../../go.mod) replaces unused transitive dependencies with
small local modules. Each stub retains the upstream module path and implements
only the API its consumer imports, so `go mod vendor` works without patches.

Revisit these replacements when upgrading libraries such as Cosign or Zarf.
