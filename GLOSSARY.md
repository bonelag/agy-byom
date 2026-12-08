# agy-byom

Local loopback gateway and Antigravity control plane that routes Antigravity requests to user-configured external and local model providers while preserving native Google OAuth passthrough.

## Language

### Cost & Telemetry

**Reference API Equivalent**:
An illustrative benchmark valuation of routed token volume priced against standard Anthropic Claude rates, used to show relative savings.
_Avoid_: Estimated API value, actual bill, invoice

**Configured Estimated Cost**:
An approximate spend calculated from user-configured or provider-advertised per-million-token rates covering uncached input, output, cache reads, and cache creation; missing pricing means unpriced rather than free.
_Avoid_: Invoice, actual cost, reference value

### Context & Routing

**Compaction**:
A session-summarization turn issued by Antigravity to condense a long conversation into a continuation summary, kept on the active model with configurable reasoning effort and prompt-cache writes skipped.
_Avoid_: Context trimming, background utility

**Background Utility Request**:
A small, tool-free, one-shot helper request (such as title generation or quick side questions) eligible to be routed to a fast background model with minimal effort and prompt-cache writes skipped.
_Avoid_: Compaction, interactive turn

**Context Trimming**:
An opt-in gateway safeguard that drops older atomic conversation turns before dispatch so a request fits within a target model's context window.
_Avoid_: Compaction, summarization

### Reasoning & Replay

**Replay Cache**:
A bounded, in-memory, server-side store that retains provider reasoning artifacts (such as cryptographic signatures or scoped reasoning text) across turns without emitting synthetic signatures onto the Antigravity wire.
_Avoid_: Prompt cache, conversation history

**Preserve Reasoning**:
An opt-in per-model behavior on OpenAI-compatible endpoints that forwards prior assistant reasoning back across multi-turn conversations, covering both tool-calling turns and plain assistant replies.
_Avoid_: Forced thinking, thought signature

### Credentials & Transfer

**Same-Origin Credential Binding**:
The rule that masked or omitted provider secrets are restored from saved configuration only when the target provider endpoint remains on the exact same canonical scheme, host, and effective port.
_Avoid_: Key reuse, wildcard secret restore
