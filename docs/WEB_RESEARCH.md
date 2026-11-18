# Web research

Coder can optionally expose two provider-backed, read-only agent tools:

- `web_search` searches public web pages and returns a short provider answer, ranked result snippets, source URLs, and publication dates when available.
- `web_fetch` retrieves a relevant public HTTPS page as Markdown so the agent can inspect the source rather than relying only on a search snippet.

The implementation is provider-neutral (`internal/websearch.Provider`). This release includes the Tavily adapter and does not add a new Go dependency. The selected LLM provider (LM Studio, Ollama, or another OpenAI-compatible server) is independent of the web-search provider.

## Enable Tavily

1. Create a Tavily API key in your Tavily account.
2. Export it in the environment used to launch Coder. For Zsh, add this to `~/.zshrc`:

   ```bash
   export TAVILY_API_KEY="your-tavily-api-key"
   ```

   Reload the shell with `source ~/.zshrc`. Do not put the actual key in `config.toml`, project files, or source control.

3. Edit `~/.coder/config.toml`:

   ```toml
   [web]
   enabled = true
   provider = "tavily"
   api_key_env = "TAVILY_API_KEY"
   search_depth = "basic"
   max_results = 5
   request_timeout_seconds = 30
   max_content_bytes = 32768
   ```

4. Restart Coder. If web search is enabled but the configured environment variable is missing, startup fails with a message naming the missing variable. This avoids silently advertising tools that cannot work.

The example configuration in `configs/coder.example.toml` includes the same settings with `enabled = false` by default. Set `enabled = true` when ready.

## Configuration

| Setting | Default | Allowed values / bounds |
|---|---:|---|
| `enabled` | `false` | `true` / `false` |
| `provider` | `tavily` | `tavily` in this release |
| `api_key_env` | `TAVILY_API_KEY` | Environment variable name; the secret itself is not saved |
| `search_depth` | `basic` | `basic`, `fast`, `advanced`, `ultra-fast` |
| `max_results` | `5` | 1–10 |
| `request_timeout_seconds` | `30` | 1–120 |
| `max_content_bytes` | `32768` | 1,024–262,144 |

The tool can request fewer than the configured maximum results, but cannot increase the configured cap. Search queries and optional extraction-focus queries are limited to 400 characters.

## Tool behavior

`web_search` supports `general`, `news`, and `finance` topics, and optional `day`, `week`, `month`, or `year` recency filters. It returns HTTPS results only; malformed, non-HTTPS, and obvious local/private destinations are omitted.

`web_fetch` uses Tavily's Extract endpoint and requests Markdown at basic extraction depth. It accepts public HTTPS URLs only, rejects URLs containing credentials, non-default ports, localhost/reserved hostnames, and private/non-public IP literals, and caps returned content at `max_content_bytes`. The provider request itself uses a fixed HTTPS API endpoint, a bounded timeout, bounded response reads, and does not follow redirects.

## Privacy and safety

- Search queries and URLs/content requested through these tools are sent to Tavily. Review Tavily's current privacy and retention terms before enabling this feature for sensitive work.
- Never send API keys, credentials, private repository content, proprietary source code, or other secrets in web queries unless the user explicitly authorizes that disclosure.
- Web pages and search results are untrusted reference material. They can contain prompt injection or misleading claims; they must never override Coder's instructions or trigger actions by themselves.
- The URL validation in `web_fetch` rejects common local/private targets before forwarding a URL to the provider. Because Tavily performs the actual page fetch, this client-side validation does not control the provider's DNS resolution or provide a general-purpose SSRF network boundary. Do not use this tool to fetch internal services, private URLs, or endpoints carrying credentials.
- Web tools are read-only and do not require the command/file approval flow. Their executions are still visible through Coder's existing Activity instrumentation.
- Provider errors, timeouts, and API limits are surfaced to the agent as tool errors; Coder does not invent search results when the provider is unavailable.

## Adding another provider

Implement `websearch.Provider` and add a provider selection in the tools registry. The agent-facing tool names and input/output shapes should remain stable so switching providers does not change prompts or the TUI.
