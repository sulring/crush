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

## Command line

```bash
crush index status                         # size, embedding progress, path
crush index sync                           # update now and embed everything pending
crush index search "how are slots validated" --path api
crush index rebuild [--vectors]            # start over, or recompute only vectors
```

`crush index search` runs the same search the agent does, which is handy for
checking an embedding model or a query prefix before relying on it.
