# Codebase search

Crush keeps a local search index of the working directory and gives the
agent a `codebase_search` tool over it. The agent can then ask "where are
overlapping slots detected?" instead of guessing names for grep, across every
repository and language under the working directory at once.

The index combines two rankings:

- **Keyword (BM25)**, always on. Compound identifiers are split into words, so
  "conflict detector" finds `ConflictDetector` and `conflict_detector`.
- **Semantic**, when you configure an embedding model. Each chunk gets a
  vector; queries are matched by meaning, which helps most when the question
  uses different words than the code.

Results from both are merged (reciprocal rank fusion). grep remains the tool
for exact identifiers and strings; the prompt tells the agent so.

## What gets indexed

Every text file under the working directory, except:

- what `.gitignore`/`.crushignore` exclude (nested ignore files are honored,
  also when the working directory holds several repositories);
- hidden directories (`.git`, `.idea`, `.claude`, …), except `.github`,
  `.gitlab`, `.circleci`, `.devcontainer` and a few other CI directories;
- binary and minified files, and files over 1 MB;
- files that commonly hold credentials: `.env*` (not `.env.example`), `*.pem`,
  `*.key`, `*.p12`, keystores, SSH keys, `secrets.json`, `.netrc`, …;
- paths you list in `options.index.exclude`.

Files are split along their structure: classes and their members for
brace languages (Java, Groovy, Kotlin, TypeScript, JavaScript, Go, C#, Rust,
…), indentation blocks for Python and YAML (with key paths such as
`spring.datasource`), sections for Markdown, and whole files for small HTML
templates. Anything else is split into overlapping windows.

The index lives in Crush's cache directory (`~/.cache/crush/index/`), never
in the project. `crush index status` prints its path.

## Keeping it current

You don't need to do anything. While Crush runs it:

- scans the directory on start; unchanged files are skipped by size and
  modification time;
- re-indexes files the agent edits right away, and embeds their chunks first;
- watches the directory for other changes (your editor, `git pull`), falling
  back to periodic rescans when the system's watch limit is reached;
- re-reads a result's file when it changed since indexing, so results never
  show stale lines.

Only changed chunks are embedded again: vectors are stored by the chunk's
content, so editing one method re-embeds that method, and switching branches
back and forth reuses vectors kept from before (unused vectors are dropped
after a week). Changing the embedding model or dimensions recomputes every
vector in the background; keyword search keeps working meanwhile.

Several Crush processes in one directory share the index: one updates it,
the others only search, and one of them takes over when the first exits.

## Semantic search

Point the index at any OpenAI-compatible `/embeddings` endpoint (vLLM,
llama.cpp, Ollama, TEI, LM Studio, or a hosted API) through a provider entry.
A provider used only for embeddings needs no chat models:

```bash
# crushrc
provider add onprem --type openai-compat --base-url https://llm.internal/v1 \
  --discover-models false
option index embedding-provider onprem
option index embedding-model qwen3-embedding-8b
option index embedding-dimensions 1024
```

```json
{
  "providers": {
    "onprem": { "type": "openai-compat", "base_url": "https://llm.internal/v1", "discover_models": false }
  },
  "options": {
    "index": {
      "embedding": { "provider": "onprem", "model": "qwen3-embedding-8b", "dimensions": 1024 }
    }
  }
}
```

If the endpoint needs a key, store it with `crush secrets set onprem`.

| Option | Default | |
|---|---|---|
| `embedding.dimensions` | all | Keep only the first N dimensions (Matryoshka models such as Qwen3-Embedding, OpenAI `text-embedding-3`, Nomic). Smaller is faster and lighter, with little loss. |
| `embedding.query_prefix` | an instruction | Put before queries, not documents. Instruction-tuned models (Qwen3-Embedding, E5, GTE) expect one; set your model's recommended prefix if it differs. |
| `embedding.batch_size` | 32 | Chunks per request. |
| `embedding.concurrency` | 2 | Requests in flight. |

Your code is sent to the embedding endpoint. With an on-premises model, it
stays on your network.

If the endpoint is down, Crush retries with backoff and the search falls back
to keywords; the tool tells the agent how much of the index is embedded.

## Options

| Option | crushrc | Default |
|---|---|---|
| `options.index.enabled` | `option index enabled false` | on |
| `options.index.exclude` | `option index exclude 'generated/**'` | none |
| `options.index.max_files` | `option index max-files 100000` | 50000 |
| `options.index.max_file_size` | `option index max-file-size 2000000` | 1 MB |

Crush does not index your home directory or `/` when started there.
Disabling the `codebase_search` tool (`permissions deny codebase_search`) also
turns the index off.

## Cross references

Besides searching, the index records how the services in the working
directory connect, and gives the agent an `xref` tool over it. "Who calls
this endpoint?", "who consumes this message?" and "what breaks if this DTO
changes?" get both sides at once, across repositories and languages.

It finds:

| | Providers | Consumers |
|---|---|---|
| HTTP | Spring MVC/WebFlux, JAX-RS, Express, Nest, FastAPI, Flask, Go `net/http`, gin, echo, chi | Angular `HttpClient`, `fetch`, axios (incl. `axios.create({baseURL})`), Spring `RestTemplate`, `WebClient`, `RestClient`, Feign clients |
| RabbitMQ (Spring AMQP) | `RabbitTemplate.convertAndSend`/`send`, bindings (`BindingBuilder`, `@QueueBinding`), queue and exchange `@Bean`s | `@RabbitListener` (queues, `queuesToDeclare`, bindings), `@RabbitHandler` |
| Kafka | `KafkaTemplate.send` | `@KafkaListener` |
| Spring Cloud Stream | `StreamBridge.send`, `Supplier`/`Function` beans | `Consumer`/`Function` beans |

Values are resolved across files the way the frameworks do it:

- constants (`Routes.BASE + "/schedules"`), fields and variables, preferring the
  same class, then the same module;
- Spring properties (`@Value("${playout.exchange}")`, `${key:default}`) from
  `application*.yml`/`.properties` in the same module, without a profile
  first; `server.servlet.context-path` prefixes the module's endpoints;
- Angular `environment.ts` objects (`${environment.apiUrl}/items`), with a
  scheme and host stripped so only the path is compared;
- queue and exchange beans by method name, by parameter name, or as the
  module's only bean of that type.

A module is the nearest directory with a build file (`pom.xml`,
`build.gradle`, `package.json`, `go.mod`, `pyproject.toml`, …), so several
repositories under one working directory each resolve their own properties.

Matching then links:

- HTTP calls to endpoints by method and path, path variables matching any
  segment. A call whose base URL is only known at runtime matches on the end
  of the path and is marked *approximate*.
- RabbitMQ publishers through the exchange and routing key, bindings (topic
  `*`/`#`, direct, fanout, the default exchange) and queues to listeners.
- Kafka topics and Stream destinations by name.

When both ends name their payload, request or response type and each side
has its own copy of the class (common across repositories), the fields are
compared, and missing fields or incompatible types (a number on one side, a
string on the other) are reported as *payload drift*.

Nothing is executed: this is name and path matching, strong for the usual
patterns and silent on values computed at runtime, which it marks rather
than guesses.

### Custom conventions

Teach it in-house annotations or helpers with rules: a regular expression
whose named groups give the values (`key`; `method` and `path` for kind
`http`). Facts of one kind are matched with each other:

```json
{
  "options": {
    "index": {
      "xref": {
        "rules": [
          { "name": "command handler", "kind": "command", "role": "consumer",
            "files": "**/*.groovy", "pattern": "@PlayoutCommand\\('(?P<key>[^']+)'" },
          { "name": "command send", "kind": "command", "role": "provider",
            "pattern": "commandBus\\.send\\('(?P<key>[^']+)'" }
        ]
      }
    }
  }
}
```

`match` can be `exact` (default), `path` (URL templates) or `topic` (AMQP
wildcards). In a crushrc: `option index xref-rule '<the rule as JSON>'`.
`option index xref-disable express` turns a built-in extractor off;
`option index xref false` turns cross references off.

### In CI

```bash
crush index sync && crush index xref --check
```

lists calls to endpoints that don't exist, publishers no queue receives, and
payload drift, and exits 1 when it finds any. `--include-unused` adds
endpoints and queues nothing in the working directory uses (often fine:
external clients).

## Documentation sources

Documentation outside the code (a wiki, a Confluence crawl, a Markdown
handbook) can be indexed next to it. The agent then finds it with
`codebase_search` (results in their own section, or `source: docs` for
documentation only) and reads whole pages with `doc_page`:

```bash
option index docs wiki ~/docs/confluence/pages   # name, path
option index docs ./handbook                      # named after the directory
```

```json
{
  "options": {
    "index": {
      "docs": [
        { "name": "wiki", "path": "~/docs/confluence/pages", "exclude": ["Archive_*/**"] }
      ]
    }
  }
}
```

Each source has its own index under Crush's cache directory, keyed by its
path, so projects pointing at the same documentation share it. It uses the
project's embedding model, is scanned when Crush starts, and re-converts only
pages that changed: a fresh crawl of a wiki re-embeds only what was edited.

A source can hold:

- **Markdown and HTML files.** One page per file. The title comes from front
  matter (`title`, `url`, `updated`, `tags`), the first heading, or the file
  name; folders give the breadcrumbs. HTML keeps its `<main>` or `<article>`.
- **Page bundles**, as wiki crawlers write them: a directory per page with a
  `metadata.json`, the page content, an `attachments/` directory and child
  page directories at any depth (`children/` is common):

  ```
  Space_Home_123/
    metadata.json          {"id", "title", "url", "version", "updated", "space", "labels", "attachments"}
    content_view.html      rendered page (preferred)
    content_storage.html   Confluence storage format (fallback)
    attachments/
    children/Child_456/…
  ```

  Every `metadata.json` field is optional, and the usual spellings work, as
  do Confluence's REST shapes copied as they are: `version` as a number or
  `{"number", "when"}`; the date as `updated`, `when` or `last_modified`; the
  space as `space`, `space_key` or `{"key"}`; labels as strings or
  `{"results": [{"name"}]}`. Attachments may name their saved file (`file`,
  `filename`, `saved_as`, `path`); otherwise they are matched to saved files
  by name, even when the crawler changed it. `content_files` lists the content
  file names to look for, in order, if yours differ.

Confluence markup, rendered (`body.view`) or in storage format
(`body.storage`), becomes plain Markdown: code blocks, tables, panels as
quotes (`> **Warning:**`), expand sections and Jira keys stay; navigation
macros (child page lists, tables of contents) and icons go. Text attachments
(JSON, XML, YAML, SQL, scripts…) are searchable as part of their page;
draw.io diagrams contribute their labels. Images are listed, not read.

Before anything is stored or sent to the embedding model, credentials in the
text are masked: private keys, authorization headers, passwords in URLs,
well-known token formats, and values of keys named like credentials
(`password: …`, `clientSecret=…`). References such as `${DB_PASSWORD}` stay.

Documentation and code are linked both ways. `doc_page` lists the code files
naming what a page describes (identifiers, routes, queue names it mentions),
and `xref` lists the pages mentioning a connection's route, queue or payload
class. Docs can be outdated; the agent is told to trust the code when they
disagree.

## Command line

```bash
crush index status [--source wiki]         # size, embedding progress, path (every index)
crush index sync [--source docs]           # update now and embed everything pending
crush index search "how are slots validated" --path api
crush index search --source docs "time zone of the date filter"
crush index page 662745396                 # a doc page as the agent reads it (ID, title, "Parent › Title")
crush index rebuild [--vectors]            # start over, or recompute only vectors
crush index xref "GET /api/schedules/{id}" # both ends of a connection
crush index xref ScheduleUpdated           # by payload, class, handler, queue, file:line
crush index xref --list [--kind amqp]      # every connection
crush index xref --check                   # problems; exit 1 if any
```

`crush index search` runs the same search the agent does, which is handy for
checking an embedding model or a query prefix before relying on it.
