Reads a page of the project's indexed documentation (wikis, Confluence crawls, Markdown handbooks) as Markdown, with where it sits, how current it is, its child pages, attachments, and the code files that name what it describes.

<when_to_use>
- After codebase_search returned a documentation section and you need the whole page: background, examples, tables, notes around it.
- To follow the page tree: a parent or child page named in a result.
- To find the code behind a documented feature: the page's related code.
</when_to_use>

<usage>
- page takes what a search result shows after "doc_page:" (source:ID or source:path), a page ID, a title, or a breadcrumb path ("Filters › date"). An ambiguous title returns the candidates to choose from.
- Long pages come in parts; use offset to continue or to jump to the lines a search result named.
- Docs describe intent and can be outdated. Check what matters against the code; when they disagree, the code is what runs.
- Related code is matched by names and routes the page mentions; read those files before relying on the match.
</usage>
