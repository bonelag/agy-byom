# Keep the MCP server strictly read-only

The bundled MCP server (`agy-byom-telemetry`) exposes only read-only observability and catalog tools (`byom_status`, `byom_stats`, `byom_routes`, and `byom_models`) and does not expose model-invocation or text-delegation tools. Users enable the plugin's MCP server expecting zero spend risk and no side effects from untrusted prompt context, and Antigravity already provides native subagent routing for delegated inference.

## Considered Options

- **Opt-in `byom_delegate` tool**: Rejected for now because adding an inference-invoking tool to the telemetry MCP server introduces silent API-spend and prompt-injection amplification risks and blurs the boundary between observability and execution.

## Consequences

- Any future active MCP capability must be explicitly designed as a separate opt-in surface with strict payload bounds, cost guardrails, and MCP tool annotations rather than bundled into the default telemetry toolset.
