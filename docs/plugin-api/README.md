# Plugin API

The plugin API v1 documents moved to the [`pluginkit`](../../pluginkit/) module:

- [README.md](../../pluginkit/README.md): overview of task plugins
- [v1.md](../../pluginkit/v1.md): the API v1 reference
- [v1.schema.json](../../pluginkit/v1.schema.json): JSON Schema of the manifest
- [v1.d.ts](../../pluginkit/v1.d.ts): TypeScript declarations

## KKAI integration contract

The host enforces trusted tenant identity, authenticated task ownership,
durable reservations and the original funding source on shared, native and
host-owned routes. An accepted task with an uncertain result keeps its
reservation until recovery confirms a terminal outcome. See the
[host billing rules](../../pluginkit/v1.md#kkai-integration-contract).
