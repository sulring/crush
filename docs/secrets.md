# Credentials

Crush keeps provider API keys and OAuth tokens out of its config files. The
config files describe providers, models and options; the credentials live in a
separate file that agent tools cannot read. That way, asking the agent to
configure Crush ("add this model", "switch the plan slot") does not put your
keys into the conversation, and from there into the provider's logs.

## The credentials file

`~/.local/share/crush/secrets.json` (`crush secrets path`; it follows
`CRUSH_GLOBAL_DATA` and `XDG_DATA_HOME` like the data config). It has the shape
of a `crush.json` holding only credential fields, mode `0600`:

```json
{
  "providers": {
    "openrouter": { "api_key": "sk-or-…" },
    "copilot": { "oauth": { "access_token": "…", "refresh_token": "…" } }
  },
  "mcp": {
    "linear": { "oauth_token": { "access_token": "…" } }
  }
}
```

It is merged right after the global data config, so the provider settings in
your config files and the key in this file combine into one provider.

What goes there:

- Keys entered in the API key dialog and tokens from `crush login`, and their
  refreshes.
- MCP OAuth tokens.
- On startup, any `api_key`, `oauth` or MCP `oauth_token` that an older Crush
  wrote to `~/.local/share/crush/crush.json` is moved there.

Config files you write yourself are never rewritten. If one holds a literal
key, Crush logs a warning; move the key with `crush secrets set` or replace it
with a reference.

## Managing credentials

```bash
crush secrets set openrouter               # prompts without echo
pass show openrouter | crush secrets set openrouter
crush secrets list                         # names only, never values
crush secrets rm openrouter
crush secrets rm --mcp linear              # an MCP server's OAuth token
```

`set` never takes the key as an argument, so it stays out of the shell history
and the process list.

References keep working and are a good alternative: an `api_key` of
`$OPENROUTER_API_KEY` or `$(pass show openrouter)` puts only the reference in
the config.

## What the agent can and cannot see

Separate files alone would not stop an agent with a shell, so Crush adds three
more layers:

1. **File tools refuse the credentials file.** `view`, `edit`, `write`,
   `grep`, `ls` and the other tools that take a path reject it outright.
2. **Scrubbed command environment.** Commands the agent runs do not get
   environment variables that look like credentials: names ending in `_KEY`,
   `_APIKEY`, `_TOKEN`, `_SECRET`, `_PASSWORD`, `_PASSWD`, `_CREDENTIALS`,
   `_PAT`, or containing `API_KEY`, `SECRET`, `ACCESS_TOKEN`, `AUTH_TOKEN`; the
   variables provider keys and MCP headers refer to; and any variable whose
   value is a known key. Let one through with:

   ```json
   { "options": { "shell_env_passthrough": ["GH_TOKEN", "AWS_*"] } }
   ```

   or `option env-passthrough GH_TOKEN` in a crushrc. `"*"` turns scrubbing
   off. Your own `!` commands, hooks, MCP servers, LSPs and external CLI
   agents (which need their own keys) keep the full environment.
3. **Output redaction.** Crush knows the exact value of every key and token it
   loaded, and of every variable it scrubbed. Tool output, background job
   reports and external agent reports have them replaced with
   `[REDACTED:<source>]` before the model sees them, however they got there
   (a `cat` of some other file, `/proc/<pid>/environ`, a log).

Redaction catches exact values only; a key printed encoded or split would get
through. Without the [sandbox](sandbox.md), a determined command can still read
the credentials file directly (the output would be redacted, but an encoded
copy would not). With the sandbox on, the file is hidden from commands
entirely and they cannot see Crush's process, so the credentials are out of
reach.
