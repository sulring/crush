Searches the project by meaning and by keywords at once, over a local index of every file in the working directory (code, config, templates, docs), and over any documentation sources configured next to it (wikis, Confluence crawls). Returns the best-matching chunks (a function, a class header, a config section, a doc section) with file paths, line ranges and the first lines of each.

<when_to_use>
- Questions in plain words where you do not know the names yet: "where are playout slots checked for overlaps", "how does the client refresh its auth token", "what configures the RabbitMQ retry policy".
- Finding where a concept lives across several repositories or languages at once.
- A first look at an unfamiliar area before reading files.
</when_to_use>

<when_not_to_use>
- Exact identifiers, strings or regexes you already know: use grep, which finds every match, not just the best ones.
- File names or extensions: use glob.
- Definitions, references and callers of a symbol: use the LSP tools when available.
</when_not_to_use>

<usage>
- Write the query as a question or a description of what the code does; include likely names if you have them.
- path narrows the search to a directory ("api", "client/src/app") or a glob ("**/*.groovy").
- source picks what to search when documentation sources exist: all (default; code and docs in separate sections), code, docs, or one source by name. Ask docs for intent, conventions and background; ask code for what actually runs.
- Results are a starting point: read the files before relying on them, and use grep to find every occurrence once you know the name.
- When the index has no embedding model, or is still embedding, the search is keyword-only and works best with words that appear in the code.
</usage>
